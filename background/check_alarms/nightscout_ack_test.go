package check_alarms

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/sql/alarmsdb"
	"nighttroop.t1d.nz/server/nightscoutapi/nsutils"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/settings"
)

// A Nightscout ack snoozes only the alarms that alert as it comes, up to its level. So an ack of a high does not
// silence the urgent low, or the low, that starts within its silence time: a person who acks what they hear has not
// been told of what they do not.
func TestANightscoutAckSnoozesOnlyWhatAlerts(t *testing.T) {
	r := newRig(t)
	// The ack snoozes from the time it comes, so the rig's time is now
	r.now = time.Now().Truncate(time.Second)
	identity := r.identities()[0].ID
	r.alarmsOn(identity, settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)},
		Low:  settings.TimedAlarm{Enabled: new(true), Minutes: new(int64(0))},
		High: settings.TimedAlarm{Enabled: new(true), Minutes: new(int64(0))}}})
	siteContext := &httputils.SiteContext{SiteID: r.site, ControlDB: r.checker.controlDB, Config: r.cfg}
	const halfHour = 30 * 60 * 1000
	ack := func(level alarms.Level) {
		require.True(t, nsutils.SnoozeAlarms(siteContext, identity, level, "default", halfHour))
	}
	// snoozed are the identity's alarms with a snooze, each time one was snoozed
	snoozed := func() []string {
		rows, err := r.alarms.IdentitySnoozes(t.Context(), alarmsdb.IdentitySnoozesParams{SiteID: r.site, IdentityID: identity})
		require.NoError(t, err)
		var all []string
		for _, row := range rows {
			all = append(all, row.AlarmType)
		}
		return all
	}
	machine := func(alarm alarms.Type, state alarms.State) string {
		return fmt.Sprint(identity, " ", alarm, " ", state)
	}

	// An ack with no alarm alerting snoozes nothing
	r.reading(100)
	require.Empty(t, r.check(false))
	ack(alarms.Urgent)
	require.Empty(t, snoozed())
	require.Empty(t, r.check(false), "nothing was snoozed, so there is nothing to check")

	// The high alerts, and its ack snoozes it at once, with no new reading: only the high
	r.now = r.now.Add(5 * time.Minute)
	r.reading(300)
	require.Equal(t, alarms.Checked{IdentityID: identity, Notifications: notified(alarms.Started, alarms.High, r.now),
		Alerting: []alarms.Type{alarms.High}}, r.check(false)[identity])
	ack(alarms.Warn)
	require.Equal(t, []string{"high"}, snoozed())
	require.Equal(t, alarms.Checked{IdentityID: identity, WasAlerting: []alarms.Type{alarms.High}}, r.check(false)[identity])
	require.Contains(t, r.machines(), machine(alarms.High, alarms.Snoozed))

	// The urgent low starts within the high's silence time, and notifies at once, as the high clears
	r.now = r.now.Add(5 * time.Minute)
	r.reading(50)
	require.Equal(t, alarms.Checked{IdentityID: identity, Alerting: []alarms.Type{alarms.UrgentLow}, Notifications: []alarms.Notification{
		{Type: alarms.UrgentLow, Kind: alarms.Started, At: r.now.UnixMilli()}, {Type: alarms.High, Kind: alarms.Cleared, At: r.now.UnixMilli()}}},
		r.check(false)[identity])

	// An ack at the warn level does not snooze the urgent low, nor the low it quiets
	ack(alarms.Warn)
	require.Equal(t, []string{"high"}, snoozed())
	require.Empty(t, r.check(false))
	require.Contains(t, r.machines(), machine(alarms.UrgentLow, alarms.Alerting))

	// An ack at the urgent level snoozes it at once
	ack(alarms.Urgent)
	require.Equal(t, []string{"high", "urgent_low"}, snoozed())
	require.Equal(t, alarms.Checked{IdentityID: identity, WasAlerting: []alarms.Type{alarms.UrgentLow}}, r.check(false)[identity])
	require.Contains(t, r.machines(), machine(alarms.UrgentLow, alarms.Snoozed))

	// The low, which was quiet and not alerting as the urgent low was acked, notifies as the urgent low ends
	r.now = r.now.Add(5 * time.Minute)
	r.reading(65)
	require.Equal(t, alarms.Checked{IdentityID: identity, Alerting: []alarms.Type{alarms.Low}, Notifications: []alarms.Notification{
		{Type: alarms.UrgentLow, Kind: alarms.Cleared, At: r.now.UnixMilli()}, {Type: alarms.Low, Kind: alarms.Started, At: r.now.UnixMilli()}}},
		r.check(false)[identity])
}
