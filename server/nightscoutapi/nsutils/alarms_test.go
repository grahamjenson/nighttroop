package nsutils_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/alarmsdb"
	"nighttroop.t1d.nz/data/sql/logsdb"
	"nighttroop.t1d.nz/server/nightscoutapi/nsutils"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/testutils"
)

// A Nightscout ack is a GET, which the limits of a site's writes and of its size do not count, and the alarms DB it
// writes to is every site's. So a site that has its most snooze transitions of a day has its acks refused, as one
// over the site's write limit is, with no event: a client that acks without end fills neither DB.
func TestSnoozeAlarmsRefusesASiteWithItsMostSnoozesOfADay(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, siteID, now := t.Context(), site.SiteDB.Subdomain, time.Now().UnixMilli()
	siteContext := &httputils.SiteContext{SiteID: siteID, ControlDB: controlDB, SiteDB: site.SiteDB, Config: cfg}
	events := func() int {
		rows, err := controlDB.Logs.Queries.SearchSiteEvents(ctx, logsdb.SearchSiteEventsParams{SiteID: siteID, Type: new("alarm_snoozed"), Limit: 10})
		require.NoError(t, err)
		return len(rows)
	}

	// An ack with no alarm alerting snoozes nothing, and is no event
	written := func() int64 {
		count, err := controlDB.Alarms.Queries.CountSnoozeTransitionsSince(ctx, alarmsdb.CountSnoozeTransitionsSinceParams{SiteID: siteID})
		require.NoError(t, err)
		return count
	}
	require.True(t, nsutils.SnoozeAlarms(siteContext, 7, alarms.Urgent, "default", 60000))
	require.Zero(t, written())
	require.Zero(t, events())

	// With its urgent low and low alerting, an ack of the warn level snoozes the low only, and each ack is one event
	for _, alarm := range []alarms.Type{alarms.UrgentLow, alarms.Low} {
		require.NoError(t, controlDB.Alarms.Queries.UpsertAlarm(ctx, alarmsdb.UpsertAlarmParams{SiteID: siteID, IdentityID: 7, AlarmType: string(alarm),
			State: string(alarms.Alerting), TransitionID: string(alarm), Since: now, ActiveSince: now, NotifiedAt: now}))
	}
	require.True(t, nsutils.SnoozeAlarms(siteContext, 7, alarms.Warn, "default", 60000))
	require.EqualValues(t, 1, written())
	require.True(t, nsutils.SnoozeAlarms(siteContext, 7, alarms.Urgent, "default", 60000))
	require.EqualValues(t, 3, written(), "the urgent ack snoozes both")
	require.Equal(t, 2, events())
	left := db.MaxSnoozeTransitionsADay - written()
	require.NoError(t, controlDB.WriteAlarms(ctx, func(q *alarmsdb.Queries) error {
		for i := range left {
			if _, err := db.SnoozeAlarms(ctx, q, siteID, 100+i%5, []alarms.Type{alarms.Low}, now+i, now+i+1, alarms.ByNightscout); err != nil {
				return err
			}
		}
		return nil
	}), "a snooze of one alarm, of other identities each under its share, is written until the site has its most")
	require.False(t, nsutils.SnoozeAlarms(siteContext, 7, alarms.Urgent, "default", 60000))
	require.Equal(t, 2, events(), "a refused ack is no event")
}
