package check_alarms

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/alarmsdb"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/push"
	"nighttroop.t1d.nz/utils/settings"
)

// slowApple is Apple's push service that counts the pushes it gets, and answers each as answer says, which can wait
type slowApple struct {
	mu  sync.Mutex
	got int
}

func (f *slowApple) pushes() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.got
}

// newSlowApple answers the nth push it gets, from 0, with answer's status, once answer returns
func newSlowApple(t *testing.T, answer func(r *http.Request, n int) int) *slowApple {
	fake := &slowApple{}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		n := fake.got
		fake.got++
		fake.mu.Unlock()
		w.WriteHeader(answer(r, n))
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	apns := push.DefaultAPNs
	push.DefaultAPNs = &push.APNs{Client: server.Client(), Host: server.URL}
	t.Cleanup(func() { push.DefaultAPNs = apns })
	return fake
}

// restart has the rig check with a new checker over the same DBs, as a server that starts does, and sends what the
// last did not, as the server's start does
func (r *rig) restart() {
	r.checker = NewChecker(r.cfg, r.checker.controlDB)
	r.checker.now = func() time.Time { return r.now }
	r.checker.PushUnsent(context.Background())
	r.checker.pushing.Wait()
}

// unsent is the notification of each transition of the rig's site with a push that was never tried, the oldest first
func (r *rig) unsent() []string {
	rows, err := r.alarms.UnsentAlarmPushes(r.t.Context(), alarmsdb.UnsentAlarmPushesParams{Since: r.now.Add(-time.Hour).UnixMilli()})
	require.NoError(r.t, err)
	var all []string
	for _, row := range rows {
		all = append(all, row.AlarmType+" "+*row.PushNotificationJson)
	}
	return all
}

// A server that stops, or dies, after an alarm's transition is committed and before its push is sent leaves the push
// to the next server, which sends it as it starts, once: not again at its checks, nor at another start
func TestAPushLostAsTheServerStopsIsSentAtTheNextStart(t *testing.T) {
	release := make(chan struct{})
	apple := newSlowApple(t, func(_ *http.Request, n int) int {
		if n == 0 {
			<-release // the server dies with this push not answered
			return http.StatusServiceUnavailable
		}
		return http.StatusOK
	})
	r, _, _ := pushRig(t)
	r.credential()
	r.reading(50)
	require.NoError(t, r.checker.Check(context.Background(), false)) // commits, and its push is not answered
	require.Eventually(t, func() bool { return apple.pushes() == 1 }, 5*time.Second, 10*time.Millisecond)
	old := r.checker
	t.Cleanup(func() {
		close(release)
		old.pushing.Wait()
	})
	require.Len(t, r.unsent(), 1)
	require.Contains(t, r.unsent()[0], `"notification":"started"`)

	r.restart()
	require.Equal(t, 2, apple.pushes(), "the new server sends the urgent low as it starts")
	require.Len(t, r.pushed(), 1, "and records it")
	require.Contains(t, r.pushed()[0], `"notification":"started"`)
	require.Empty(t, r.unsent())

	// Its checks do not send it again, until the alarm repeats
	r.check(true)
	for range 4 {
		r.now = r.now.Add(time.Minute)
		r.check(true)
		require.Equal(t, 2, apple.pushes())
	}
	// Nor does another start
	r.restart()
	require.Equal(t, 2, apple.pushes())
	r.now = r.now.Add(time.Minute)
	r.check(true)
	require.Equal(t, 3, apple.pushes(), "the repeat")
}

// The first check of a server can run before the pushes of the last are sent, and neither sends the other's
func TestTheFirstCheckDoesNotSendAnUnsentPushToo(t *testing.T) {
	apple := newSlowApple(t, func(*http.Request, int) int { return http.StatusOK })
	r, _, _ := pushRig(t)
	r.reading(50)
	r.check(false) // the site has no push credential yet, so the push is not tried
	require.Len(t, r.unsent(), 1)
	r.credential()

	r.checker = NewChecker(r.cfg, r.checker.controlDB)
	r.checker.now = func() time.Time { return r.now }
	r.check(true)
	require.Zero(t, apple.pushes(), "a check sends only the pushes of its own transitions")
	r.checker.PushUnsent(context.Background())
	r.now = r.now.Add(time.Minute)
	r.reading(48)
	r.check(false)
	require.Equal(t, 1, apple.pushes())
}

// A push that was not sent is sent at the start only if it is still true: it is of the last few minutes, no later
// transition of its alarm took its place, its alarm is not snoozed, and its identity and site still get pushes
func TestAnUnsentPushThatIsNotTrueNowIsNotSentAtTheStart(t *testing.T) {
	low := settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}}}
	for name, test := range map[string]struct {
		after func(r *rig, identity int64)
		sent  []string
	}{
		"as it was":                      {func(*rig, int64) {}, []string{"started"}},
		"within the shortest repeat":     {func(r *rig, _ int64) { r.now = r.now.Add(unsentPushAge) }, []string{"started"}},
		"older than the shortest repeat": {func(r *rig, _ int64) { r.now = r.now.Add(unsentPushAge + time.Millisecond) }, nil},
		"the alarm cleared: only that it cleared": {func(r *rig, _ int64) {
			r.now = r.now.Add(time.Minute)
			r.reading(100)
			r.check(false)
		}, []string{"cleared"}},
		"the alarm cleared and started again: not that it cleared": {func(r *rig, _ int64) {
			r.now = r.now.Add(time.Minute)
			r.reading(100)
			r.check(false)
			r.now = r.now.Add(time.Minute)
			r.reading(45)
			r.check(false)
		}, nil},
		"snoozed": {func(r *rig, identity int64) { r.snooze(identity, alarms.UrgentLow, r.now.Add(time.Hour)) }, nil},
		"a snooze that ended": {func(r *rig, identity int64) {
			r.snooze(identity, alarms.UrgentLow, r.now.Add(time.Minute))
			r.now = r.now.Add(2 * time.Minute)
		}, []string{"started"}},
		"the identity turned its pushes off": {func(r *rig, identity int64) {
			off := low
			off.Notifications.Enabled = new(false)
			require.NoError(r.t, r.control.UpdateSiteIdentitySettings(r.t.Context(), controldb.UpdateSiteIdentitySettingsParams{ID: identity, SiteID: r.site, SettingsJson: settings.StoredOf(off)}))
		}, nil},
		"the identity is disabled": {func(r *rig, identity int64) {
			require.NoError(r.t, r.control.UpdateSiteIdentityEnabled(r.t.Context(), controldb.UpdateSiteIdentityEnabledParams{SiteID: r.site, ID: identity, Enabled: false}))
		}, nil},
		"the site is not live": {func(r *rig, _ int64) {
			_, err := r.control.DisableSite(r.t.Context(), controldb.DisableSiteParams{ID: r.site})
			require.NoError(r.t, err)
		}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			apple := newFakeApple(t)
			r, identity, _ := pushRig(t)
			r.reading(50)
			r.check(false) // the site has no push credential yet, so no push is tried
			test.after(r, identity)
			r.credential()
			require.Empty(t, apple.sent(), "nothing is sent before the start")

			r.restart()
			var sent []string
			for _, p := range apple.sent() {
				require.Equal(t, carerToken, p.Token)
				kind := "started"
				if strings.Contains(p.Title, "cleared") {
					kind = "cleared"
				}
				sent = append(sent, kind)
			}
			// An alarm that starts again after it cleared can push that it started, which is true
			if strings.Contains(name, "started again") {
				require.NotContains(t, sent, "cleared")
				return
			}
			require.Equal(t, test.sent, sent)
		})
	}
}

// Stop waits for a push being sent, so the push is sent and recorded before the DBs close. Then no check runs, and
// no push starts, as none would be waited for.
func TestStopWaitsForAPushBeingSent(t *testing.T) {
	release := make(chan struct{})
	apple := newSlowApple(t, func(*http.Request, int) int {
		<-release
		return http.StatusOK
	})
	r, identity, _ := pushRig(t)
	r.credential()
	r.reading(50)
	require.NoError(t, r.checker.Check(context.Background(), false))
	require.Eventually(t, func() bool { return apple.pushes() == 1 }, 5*time.Second, 10*time.Millisecond)

	stopped := make(chan bool)
	go func() { stopped <- r.checker.Stop(StopTimeout) }()
	select {
	case <-stopped:
		require.Fail(t, "Stop did not wait for the push")
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	require.True(t, <-stopped, "the push was sent")
	require.Len(t, r.pushed(), 1, "and recorded before Stop returned")

	// A check after the stop changes no alarm, and a push after it is not started, with no panic of the wait group
	r.now = r.now.Add(time.Minute)
	r.reading(100)
	require.NoError(t, r.checker.Check(context.Background(), true))
	require.Equal(t, []string{fmt.Sprint(identity, " urgent_low alerting")}, r.machines())
	for range 100 {
		go r.checker.Stop(time.Second)
		r.checker.send(context.Background(), r.site, []db.AlarmPush{{TransitionID: "none", IdentityID: 1, Notification: alarms.Notification{Type: alarms.UrgentLow, Kind: alarms.Started}}})
	}
	r.checker.pushing.Wait()
	require.Equal(t, 1, apple.pushes())
}

// A push service that does not answer does not hang the stop: Stop returns at its timeout, and the push it did not
// wait for is still unsent, for the next start
func TestStopDoesNotWaitForAPushServiceThatHangs(t *testing.T) {
	release := make(chan struct{})
	apple := newSlowApple(t, func(*http.Request, int) int {
		<-release
		return http.StatusServiceUnavailable
	})
	r, _, _ := pushRig(t)
	r.credential()
	t.Cleanup(func() {
		close(release)
		r.checker.pushing.Wait()
	})
	r.reading(50)
	require.NoError(t, r.checker.Check(context.Background(), false))
	require.Eventually(t, func() bool { return apple.pushes() == 1 }, 5*time.Second, 10*time.Millisecond)

	start := time.Now()
	require.False(t, r.checker.Stop(100*time.Millisecond), "the push is not sent")
	require.Less(t, time.Since(start), 2*time.Second)
	require.Len(t, r.unsent(), 1)
	// The longest a stop waits is what a check's pushes are sent for and a little more, far less than a deploy has
	require.Greater(t, StopTimeout, pushTimeout)
	require.Less(t, StopTimeout, time.Minute)
}
