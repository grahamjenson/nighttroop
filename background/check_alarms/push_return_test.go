package check_alarms

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/settings"
)

// An urgent low that clears and starts again inside its repeat is pushed as it starts again, as a critical alert with
// a collapse ID of its own: the last push of an alerting alarm is never "cleared"
func TestAnAlarmThatStartsAgainAfterItClearedIsPushed(t *testing.T) {
	apple := newFakeApple(t)
	r, identity, _ := pushRig(t)
	r.credential()
	r.reading(50)
	r.check(false)
	r.now = r.now.Add(time.Minute)
	r.reading(70) // one reading over the urgent low
	r.check(false)
	r.now = r.now.Add(time.Minute)
	r.reading(45) // and under it again, 2 minutes after it started
	checked := r.check(false)

	require.Equal(t, []alarms.Type{alarms.UrgentLow}, checked[identity].Alerting)
	sent := apple.sent()
	require.Len(t, sent, 3)
	require.Equal(t, "Urgent low cleared", sent[1].Title)
	require.Equal(t, sent[0].CollapseID, sent[1].CollapseID)
	require.Equal(t, applePush{Token: carerToken, CollapseID: sent[2].CollapseID, Title: "Urgent low",
		Body: "Glucose 2.5 mmol/L. The alarm started on " + r.site + ".", Level: "critical"}, sent[2])
	require.NotEqual(t, sent[0].CollapseID, sent[2].CollapseID)

	// It then repeats from when it started again, not from its first start
	r.now = r.now.Add(4 * time.Minute)
	r.check(true)
	require.Len(t, apple.sent(), 3)
	r.now = r.now.Add(time.Minute)
	r.check(true)
	require.Len(t, apple.sent(), 4)
	require.Equal(t, sent[2].CollapseID, apple.sent()[3].CollapseID)
}

// An urgent low that improves to a low is pushed "cleared", and then the low, which was quiet behind it, though the
// low notified inside its repeat: the newest push is the alarm that alerts
func TestALowIsPushedAsItsUrgentLowClears(t *testing.T) {
	apple := newFakeApple(t)
	r, identity, _ := pushRig(t)
	r.credential()
	require.NoError(t, r.control.UpdateSiteIdentitySettings(t.Context(), controldb.UpdateSiteIdentitySettingsParams{ID: identity, SiteID: r.site,
		SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)},
			Low: settings.TimedAlarm{Enabled: new(true), Minutes: new(int64(0))}}})}))
	r.reading(70)
	r.check(false)
	r.now = r.now.Add(5 * time.Minute)
	r.reading(50)
	r.check(false)
	r.now = r.now.Add(5 * time.Minute)
	r.reading(60)
	checked := r.check(false)

	require.Equal(t, []alarms.Type{alarms.Low}, checked[identity].Alerting)
	sent := apple.sent()
	require.Len(t, sent, 4)
	titles := []string{sent[0].Title, sent[1].Title, sent[2].Title, sent[3].Title}
	require.Equal(t, []string{"Low", "Urgent low", "Urgent low cleared", "Low"}, titles)
	require.Equal(t, applePush{Token: carerToken, CollapseID: sent[0].CollapseID, Title: "Low",
		Body: "Glucose 3.3 mmol/L. The alarm is still active on " + r.site + ".", Level: "critical"}, sent[3])
}
