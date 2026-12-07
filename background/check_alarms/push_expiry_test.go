package check_alarms

import (
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/settings"
)

// Each push of an alarm tells Apple when to stop trying to deliver it, and to deliver it at once: a start and a repeat
// until 2 minutes after the alarm's repeat is due (7 minutes for the urgent low, 17 for no data), and "cleared" for an
// hour. So a phone that was off is not told hours later that an alarm started.
func TestAnAlarmPushExpires(t *testing.T) {
	apple := newFakeApple(t)
	r, identity, _ := pushRig(t)
	r.credential()
	require.NoError(t, r.control.UpdateSiteIdentitySettings(t.Context(), controldb.UpdateSiteIdentitySettingsParams{ID: identity, SiteID: r.site,
		SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)},
			NoData: settings.TimedAlarm{Enabled: new(true), Minutes: new(int64(20))}}})}))
	// pushed is the newest push: it is the n-th, has the title, and expires in the time from now
	pushed := func(n int, title string, expiresIn time.Duration) {
		t.Helper()
		sent := apple.sent()
		require.Len(t, sent, n)
		require.Equal(t, title, sent[n-1].Title)
		headers := apple.headersOf(n - 1)
		expires, err := strconv.ParseInt(headers.Get("apns-expiration"), 10, 64)
		require.NoError(t, err, "the push has no apns-expiration: %v", headers)
		// The push service's clock is the real one, not the rig's
		require.InDelta(t, time.Now().Add(expiresIn).Unix(), expires, 10)
		require.Equal(t, "10", headers.Get("apns-priority"))
	}

	r.reading(50)
	r.check(false)
	pushed(1, "Urgent low", 7*time.Minute)
	r.now = r.now.Add(5 * time.Minute)
	r.check(true)
	pushed(2, "Urgent low", 7*time.Minute)
	r.now = r.now.Add(time.Minute)
	r.reading(100)
	r.check(false)
	pushed(3, "Urgent low cleared", time.Hour)

	r.now = r.now.Add(20 * time.Minute)
	r.check(true)
	pushed(4, "No data", 17*time.Minute)
	r.now = r.now.Add(15 * time.Minute)
	r.check(true)
	pushed(5, "No data", 17*time.Minute)
	r.reading(100)
	r.check(false)
	pushed(6, "No data cleared", time.Hour)
}

// A start and a repeat of each alarm expire after the alarm's next repeat is due, so one is always being tried while
// the alarm alerts, and before two repeats, so a phone is told of no alarm older than that. "cleared" expires in an
// hour, whatever the alarm.
func TestPushExpiresInOfEachAlarm(t *testing.T) {
	for _, alarm := range alarms.Types {
		repeat := time.Duration(alarm.RepeatMs()) * time.Millisecond
		require.Positive(t, repeat, alarm)
		for _, kind := range []alarms.Kind{alarms.Started, alarms.Repeated} {
			expiresIn := pushExpiresIn(alarms.Notification{Type: alarm, Kind: kind})
			require.Equal(t, repeat+2*time.Minute, expiresIn, alarm)
			// The repeat is found at most a minute late, and its pushes are sent within pushTimeout
			require.Greater(t, expiresIn, repeat+time.Minute+pushTimeout, alarm)
			require.Less(t, expiresIn, 2*repeat, alarm)
		}
		require.Equal(t, time.Hour, pushExpiresIn(alarms.Notification{Type: alarm, Kind: alarms.Cleared}), alarm)
	}
}
