package check_alarms

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/alarms/alarming"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/push"
	"nighttroop.t1d.nz/utils/settings"
)

// answeredPush is one push the answering Apple got: its device token, its body, and when
type answeredPush struct {
	Token, Body string
	At          time.Time
}

// answeringApple is Apple's push service with an answer the test sets for each push, by its device token and how
// many pushes came before it: the status and the reason. An answer may wait, as a push that Apple does not answer.
type answeringApple struct {
	mu     sync.Mutex
	got    []answeredPush
	answer func(r *http.Request, token string, n int) (int, string)
}

func (f *answeringApple) pushes() []answeredPush {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]answeredPush(nil), f.got...)
}

// to are the pushes it got for the device token
func (f *answeringApple) to(token string) []answeredPush {
	var all []answeredPush
	for _, p := range f.pushes() {
		if p.Token == token {
			all = append(all, p)
		}
	}
	return all
}

// newAnsweringApple is the Apple the server's pushes go to, each given up after timeout, as push.DefaultAPNs does
// after 10 seconds
func newAnsweringApple(t *testing.T, timeout time.Duration) *answeringApple {
	fake := &answeringApple{}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			APS struct {
				Alert push.Alert `json:"alert"`
			} `json:"aps"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		token := strings.TrimPrefix(r.URL.Path, "/3/device/")
		fake.mu.Lock()
		n, answer := len(fake.got), fake.answer
		fake.got = append(fake.got, answeredPush{Token: token, Body: payload.APS.Alert.Body, At: time.Now()})
		fake.mu.Unlock()
		status, reason := http.StatusOK, ""
		if answer != nil {
			status, reason = answer(r, token, n)
		}
		w.WriteHeader(status)
		if reason != "" {
			_, _ = w.Write([]byte(`{"reason":"` + reason + `"}`))
		}
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	client := server.Client()
	client.Timeout = timeout
	apns := push.DefaultAPNs
	push.DefaultAPNs = &push.APNs{Client: client, Host: server.URL}
	t.Cleanup(func() { push.DefaultAPNs = apns })
	return fake
}

const (
	deadToken1 = "aa11aa11aa11aa11aa11aa11aa11aa11aa11aa11aa11aa11aa11aa11aa11aa11"
	deadToken2 = "bb22bb22bb22bb22bb22bb22bb22bb22bb22bb22bb22bb22bb22bb22bb22bb22"
)

// register registers T1DCarer on one more device of the identity, and is the registration's ID
func (r *rig) register(identity int64, token string) int64 {
	row, err := push.Register(r.t.Context(), r.control, r.cfg.Security, r.site, identity, push.Registration{Provider: consts.PushProviderAPNs,
		App: "t1dcarer", BundleID: "nz.t1d.carer", Token: token, Production: true})
	require.NoError(r.t, err)
	return row.ID
}

// alarmsOn gives the identity its settings, with the alarms that are on
func (r *rig) alarmsOn(identity int64, s settings.Settings) {
	require.NoError(r.t, r.control.UpdateSiteIdentitySettings(r.t.Context(), controldb.UpdateSiteIdentitySettingsParams{ID: identity, SiteID: r.site,
		SettingsJson: settings.StoredOf(s)}))
}

// lastError is the error the registration keeps of its last push
func (r *rig) lastError(identity, registration int64) *string {
	rows, err := r.control.SearchPushRegistrations(r.t.Context(), controldb.SearchPushRegistrationsParams{SiteID: r.site, IdentityID: &identity, Limit: push.MaxRegistrations})
	require.NoError(r.t, err)
	for _, row := range rows {
		if row.ID == registration {
			return row.LastError
		}
	}
	r.t.Fatal("the registration is gone")
	return nil
}

// hang waits until the server gives the push up, as a push that Apple does not answer
func hang(r *http.Request) { <-r.Context().Done() }

// failOnce answers the first push with the status and reason, and the others with 200
func failOnce(status int, reason string) func(*http.Request, string, int) (int, string) {
	return func(_ *http.Request, _ string, n int) (int, string) {
		if n == 0 {
			return status, reason
		}
		return http.StatusOK, ""
	}
}

// An urgent low whose push Apple fails once, in a way that can pass, is sent again at once and says "started": the
// phone does not wait for the repeat, 5 minutes later, to hear of it. The record says it took two sends, with no error.
func TestAFailedPushThatCanPassIsSentAgain(t *testing.T) {
	for name, answer := range map[string]func(*http.Request, string, int) (int, string){
		"503":                      failOnce(http.StatusServiceUnavailable, "ServiceUnavailable"),
		"429":                      failOnce(http.StatusTooManyRequests, "TooManyRequests"),
		"403 ExpiredProviderToken": failOnce(http.StatusForbidden, "ExpiredProviderToken"),
		"no answer": func(r *http.Request, _ string, n int) (int, string) {
			if n == 0 {
				hang(r)
			}
			return http.StatusOK, ""
		},
	} {
		t.Run(name, func(t *testing.T) {
			apple := newAnsweringApple(t, 500*time.Millisecond)
			r, identity, registration := pushRig(t)
			r.credential()
			apple.answer = answer
			r.reading(50)
			r.check(false)
			got := apple.pushes()
			require.Len(t, got, 2, "the push that failed is sent again")
			require.Contains(t, got[1].Body, "The alarm started")
			require.Len(t, r.pushed(), 1)
			require.Contains(t, r.pushed()[0], `"sends":[{"registration_id":`+strconv.FormatInt(registration, 10)+`,"app":"t1dcarer","attempts":2}]`)
			require.Nil(t, r.lastError(identity, registration), "the registration keeps the last send's result")

			// The push that passed is the alarm's start, so its repeat is due as for any other
			for i := 1; i <= 4; i++ {
				r.now = r.now.Add(time.Minute)
				r.check(true)
				require.Len(t, apple.pushes(), 2, "minute %d", i)
			}
			r.now = r.now.Add(time.Minute)
			r.check(true)
			require.Len(t, apple.pushes(), 3)
			require.Contains(t, apple.pushes()[2].Body, "still active")
		})
	}
}

// A low whose first push Apple fails once reaches the phone at once, not with its repeat 15 minutes later
func TestAFailedLowPushIsSentAgain(t *testing.T) {
	apple := newAnsweringApple(t, 10*time.Second)
	r, identity, _ := pushRig(t)
	r.credential()
	r.alarmsOn(identity, settings.Settings{Alarms: settings.Alarms{Low: settings.TimedAlarm{Enabled: new(true)}}})
	apple.answer = failOnce(http.StatusServiceUnavailable, "ServiceUnavailable")
	// Readings under the low, not the urgent low, each 5 minutes until the low starts
	for i := 0; i < 12 && len(apple.pushes()) == 0; i++ {
		r.now = r.now.Add(5 * time.Minute)
		r.reading(65)
		r.check(false)
	}
	got := apple.pushes()
	require.Len(t, got, 2, "the low started, its push failed, and was sent again in the same check")
	require.Contains(t, got[1].Body, "The alarm started")
	require.Contains(t, r.pushed()[0], `"attempts":2`)
}

// A failure that cannot pass is sent once: sent again, it fails again
func TestAFailedPushThatCannotPassIsNotSentAgain(t *testing.T) {
	for name, answer := range map[string][2]any{
		"a payload Apple cannot read":      {http.StatusBadRequest, "PayloadEmpty"},
		"a topic the key cannot push to":   {http.StatusBadRequest, "TopicDisallowed"},
		"a provider token Apple refuses":   {http.StatusForbidden, "InvalidProviderToken"},
		"a device that removed the app":    {http.StatusGone, "Unregistered"},
		"a token of the other environment": {http.StatusBadRequest, "BadDeviceToken"},
		"a token of another app":           {http.StatusBadRequest, "DeviceTokenNotForTopic"},
	} {
		t.Run(name, func(t *testing.T) {
			apple := newAnsweringApple(t, 10*time.Second)
			r, _, _ := pushRig(t)
			r.credential()
			apple.answer = func(*http.Request, string, int) (int, string) { return answer[0].(int), answer[1].(string) }
			r.reading(50)
			r.check(false)
			require.Len(t, apple.pushes(), 1)
			require.Len(t, r.pushed(), 1)
			require.Contains(t, r.pushed()[0], `"error":"`)
			require.NotContains(t, r.pushed()[0], `"attempts"`)
		})
	}
}

// A push that is sent three times spends the site's push limit once, and a push the limit refuses is not sent
func TestAPushSentAgainSpendsThePushLimitOnce(t *testing.T) {
	apple := newAnsweringApple(t, 10*time.Second)
	r, _, _ := pushRig(t)
	r.credential()
	apple.answer = func(*http.Request, string, int) (int, string) {
		return http.StatusServiceUnavailable, "ServiceUnavailable"
	}
	limiter := r.cfg.RateLimiters.SitePushLimiter(r.site)
	before := limiter.TokensAt(time.Now())
	r.reading(50)
	r.check(false)
	require.Len(t, apple.pushes(), 3)
	require.Contains(t, r.pushed()[0], `"error":"Apple refused the push: 503 ServiceUnavailable","attempts":3`)
	// The limit fills by far less than one push in the time of the test
	require.InDelta(t, before-1, limiter.TokensAt(time.Now()), 0.9, "three sends of one push spend one push")

	// With only the half for remote commands left, the repeat is refused, and the sends again are no way past that
	require.True(t, limiter.AllowN(time.Now(), int(limiter.TokensAt(time.Now()))-limiter.Burst()/2))
	r.now = r.now.Add(5 * time.Minute)
	r.check(true)
	require.Len(t, apple.pushes(), 3, "a push the limit refuses is not sent, and not sent again")
	require.Contains(t, r.pushed()[0], `"error":"the site's push limit is reached"`)
	require.NotContains(t, r.pushed()[0], `"attempts"`)
}

// Devices whose pushes Apple does not answer delay no other phone: the identity's working phone and the other
// identity's phone are sent the urgent low at once. Each device that hangs is sent again, then recorded as failed
// after the working phone, which is recorded with no error.
func TestHangingDevicesDoNotDelayTheOtherPhones(t *testing.T) {
	timeout := 10 * time.Second // as the server's
	apple := newAnsweringApple(t, timeout)
	r, identity, registration := pushRig(t) // the first identity has carerToken, the second otherToken
	r.credential()
	r.alarmsOn(r.identities()[1].ID, settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}}})
	// Two newer registrations of the first identity, an old phone and a tablet, hang. They are first: newest first.
	dead1, dead2 := r.register(identity, deadToken1), r.register(identity, deadToken2)
	// They hang until the working phones have their pushes, then their connection breaks, as one that times out does:
	// the test waits for no timeout, and a busy machine cannot give a hanging push up before the working phones
	broken := make(chan struct{})
	breakDead := sync.OnceFunc(func() { close(broken) })
	defer breakDead()
	apple.answer = func(req *http.Request, token string, _ int) (int, string) {
		if token == deadToken1 || token == deadToken2 {
			select {
			case <-broken:
				panic(http.ErrAbortHandler)
			case <-req.Context().Done():
			}
		}
		return http.StatusOK, ""
	}
	r.reading(50)
	start := time.Now()
	require.NoError(t, r.checker.Check(context.Background(), false))
	require.Less(t, time.Since(start), timeout, "the check does not wait for its pushes")
	require.Eventually(t, func() bool { return len(apple.to(carerToken)) == 1 && len(apple.to(otherToken)) == 1 }, timeout-500*time.Millisecond, 5*time.Millisecond,
		"both working phones are sent the urgent low before one hanging push is given up")
	breakDead()
	r.checker.pushing.Wait()
	require.Len(t, apple.to(deadToken1), 3)
	require.Len(t, apple.to(deadToken2), 3)
	require.Len(t, apple.to(carerToken), 1, "a phone that was sent the push is not sent it again")

	rows, err := r.alarms.AlarmTransitions(t.Context(), r.site, r.now.UnixMilli(), r.now.UnixMilli()+1, nil, 100)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	for _, row := range rows {
		require.NotNil(t, row.PushNotificationAt)
		if row.IdentityID != identity {
			require.NotContains(t, *row.PushNotificationJson, `"error"`)
			continue
		}
		for _, dead := range []int64{dead1, dead2} {
			require.Contains(t, *row.PushNotificationJson, `{"registration_id":`+strconv.FormatInt(dead, 10)+`,"app":"t1dcarer","error":"cannot reach Apple's push service`)
		}
		require.Contains(t, *row.PushNotificationJson, `"attempts":3}`)
		require.Contains(t, *row.PushNotificationJson, `{"registration_id":`+strconv.FormatInt(registration, 10)+`,"app":"t1dcarer"}`)
	}
}

// A hanging device of one site does not delay the push of another site
func TestAnotherSitesHangingDeviceDoesNotDelayThisSite(t *testing.T) {
	apple := newAnsweringApple(t, 10*time.Second)
	a, _, _ := pushRig(t)
	a.credential()
	b, identityB, _ := pushRig(t)
	b.credential()
	// Site B's phone has its own token, and site A's hangs until site B's phone has its push: the test waits for no
	// push to be given up
	bToken := "f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4"
	b.register(identityB, bToken)
	answered := make(chan struct{})
	answer := sync.OnceFunc(func() { close(answered) })
	defer answer()
	apple.answer = func(_ *http.Request, token string, _ int) (int, string) {
		if token == carerToken {
			<-answered
		}
		return http.StatusOK, ""
	}
	a.reading(50)
	require.NoError(t, a.checker.Check(context.Background(), false))
	require.Eventually(t, func() bool { return len(apple.pushes()) == 1 }, 2*time.Second, 5*time.Millisecond)
	b.reading(50)
	require.NoError(t, b.checker.Check(context.Background(), false))
	require.Eventually(t, func() bool { return len(apple.to(bToken)) == 1 }, 2*time.Second, 5*time.Millisecond)
	answer()
	a.checker.pushing.Wait()
	b.checker.pushing.Wait()
	require.Len(t, apple.to(carerToken), 2, "each site's push to the device that hung is sent once")
}

// The pushes of a site's checks go to one device in the order of the checks: while an alarm's "started" is not
// answered, its "cleared" waits, and is sent after it. The other identity's phone waits for neither.
func TestAClearedPushIsSentToADeviceAfterItsStart(t *testing.T) {
	apple := newAnsweringApple(t, 10*time.Second)
	r, _, _ := pushRig(t)
	r.credential()
	other := r.identities()[1].ID
	release := make(chan struct{})
	apple.answer = func(_ *http.Request, token string, n int) (int, string) {
		if token == carerToken && n == 0 {
			<-release
		}
		return http.StatusOK, ""
	}
	r.reading(50)
	require.NoError(t, r.checker.Check(context.Background(), false))
	require.Eventually(t, func() bool { return len(apple.to(carerToken)) == 1 }, 2*time.Second, 5*time.Millisecond)

	// The next check clears the first identity's alarm, and starts the other identity's
	r.alarmsOn(other, settings.Settings{Alarms: settings.Alarms{High: settings.TimedAlarm{Enabled: new(true), Minutes: new(int64(0))}}})
	r.now = r.now.Add(time.Minute)
	r.reading(300)
	require.NoError(t, r.checker.Check(context.Background(), false))
	require.Eventually(t, func() bool { return len(apple.to(otherToken)) == 1 }, 2*time.Second, 5*time.Millisecond,
		"the other identity's phone does not wait for the first identity's")
	time.Sleep(100 * time.Millisecond)
	require.Len(t, apple.to(carerToken), 1, `"cleared" waits for "started" to be answered`)
	close(release)
	r.checker.pushing.Wait()
	got := apple.to(carerToken)
	require.Len(t, got, 2)
	require.Contains(t, got[0].Body, "The alarm started")
	require.Contains(t, got[1].Body, "The alarm cleared")
	require.Empty(t, r.checker.pushTurns, "no turn is kept once its pushes are done")
}

// Once the server stops, a push that failed is not sent again, and its wait ends: nothing holds the shutdown. The
// failure is recorded.
func TestPushesAreNotSentAgainOnceTheServerStops(t *testing.T) {
	apple := newAnsweringApple(t, 10*time.Second)
	r, _, _ := pushRig(t)
	r.credential()
	r.checker.pushWaits = []time.Duration{10 * time.Second, 10 * time.Second}
	apple.answer = func(*http.Request, string, int) (int, string) {
		return http.StatusServiceUnavailable, "ServiceUnavailable"
	}
	r.reading(50)
	require.NoError(t, r.checker.Check(context.Background(), false))
	require.Eventually(t, func() bool { return len(apple.pushes()) == 1 }, 2*time.Second, 5*time.Millisecond)
	start := time.Now()
	r.checker.StopPushRetries()
	r.checker.StopPushRetries() // a second stop does nothing
	r.checker.pushing.Wait()
	require.Less(t, time.Since(start), time.Second)
	require.Len(t, apple.pushes(), 1)
	require.Contains(t, r.pushed()[0], `"error":"Apple refused the push: 503 ServiceUnavailable"`)

	// A push after the stop is sent once
	r.now = r.now.Add(5 * time.Minute)
	r.check(true)
	require.Len(t, apple.pushes(), 2)
}

// More registrations than are sent to at a time are all sent to
func TestACheckWithManyPushesSendsThemAll(t *testing.T) {
	apple := newAnsweringApple(t, 10*time.Second)
	r, identity, _ := pushRig(t)
	r.credential()
	r.alarmsOn(identity, settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}}})
	for i := range push.MaxRegistrations - 2 { // it has T1DCarer and Loop
		r.register(identity, strings.Repeat(strconv.Itoa(i), 64))
	}
	var pushes []db.AlarmPush
	for i := range 5 {
		pushes = append(pushes, db.AlarmPush{EffectKey: strconv.Itoa(i), IdentityID: identity, Notification: alarms.Notification{Type: alarms.UrgentLow, Kind: alarms.Started},
			PushNotification: db.PushNotification{Notification: "started", CollapseID: strconv.Itoa(i)}})
	}
	// The site's push limit is 30, of which alarms have 15
	r.checker.push(context.Background(), r.site, pushes)
	r.checker.pushing.Wait()
	// The limit fills by one push each 6 seconds
	require.GreaterOrEqual(t, len(apple.pushes()), 15, "45 sends, more than maxSending, of which the push limit lets 15 through")
	require.Less(t, len(apple.pushes()), 20)
	require.Empty(t, r.checker.pushTurns)
}

// A push of a check after the checker stopped does not start, as the stop would not wait for it. Its effect is not
// sent, so the next server's workflow runner sends it, after the runner's first wait, if it has not expired.
func TestAPushThatDidNotStartAsTheServerStoppedIsSentByTheNextServer(t *testing.T) {
	apple := newFakeApple(t)
	r, _, _ := pushRig(t)
	r.credential()
	require.True(t, r.checker.Stop(time.Second))
	r.reading(50)
	_, err := r.alarms.CheckAlarming(t.Context(), r.site, r.identities()[0].ID, nil,
		alarming.Check{On: []alarms.Type{alarms.UrgentLow}, Active: []alarms.Type{alarms.UrgentLow}}, r.now.UnixMilli())
	require.Error(t, err, "the push did not start")
	require.Empty(t, apple.sent())

	r.now = r.now.Add(db.EffectWaits[0])
	r.restart()
	require.Len(t, apple.sent(), 1)
	rows, err := r.alarms.AlarmTransitions(t.Context(), r.site, 0, r.now.UnixMilli(), nil, 10)
	require.NoError(t, err)
	require.NotNil(t, rows[0].PushNotificationAt, "what it sent is recorded")
}
