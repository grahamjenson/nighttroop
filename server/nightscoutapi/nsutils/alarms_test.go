package nsutils_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/logsdb"
	"nighttroop.t1d.nz/server/nightscoutapi/nsutils"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/alarms/alarming"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/testutils"
)

// A Nightscout ack is a GET, which the limits of a site's writes and of its size do not count, and the workflow DB it
// writes to is every site's. So a site that has its most snoozes of a day has its acks refused, as one over the site's
// write limit is, with no event: a client that acks without end fills neither DB.
func TestSnoozeAlarmsRefusesASiteWithItsMostSnoozesOfADay(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	controlDB.WorkflowRunner.Clock = nil // each send is at the time of its run, as the test gives it
	ctx, siteID, now := t.Context(), site.SiteDB.Subdomain, time.Now().UnixMilli()
	siteContext := &httputils.SiteContext{SiteID: siteID, ControlDB: controlDB, SiteDB: site.SiteDB, Config: cfg}
	events := func() int {
		rows, err := controlDB.Logs.Queries.SearchSiteEvents(ctx, logsdb.SearchSiteEventsParams{SiteID: siteID, Type: new("alarm_snoozed"), Limit: 10})
		require.NoError(t, err)
		return len(rows)
	}

	// An ack with no alarm alerting snoozes nothing, and is no event
	written := func() int64 {
		count, err := controlDB.CountSnoozes(ctx, siteID, nil, 0)
		require.NoError(t, err)
		return count
	}
	require.True(t, nsutils.SnoozeAlarms(siteContext, 7, alarms.Urgent, "default", 60000))
	require.Zero(t, written())
	require.Zero(t, events())

	// With its urgent low and high alerting, an ack of the warn level snoozes the high only, and each ack is one event
	alerting := alarming.Check{On: []alarms.Type{alarms.UrgentLow, alarms.High}, Active: []alarms.Type{alarms.UrgentLow, alarms.High}}
	_, err := controlDB.CheckAlarming(ctx, siteID, 7, nil, alerting, now)
	require.NoError(t, err)
	require.True(t, nsutils.SnoozeAlarms(siteContext, 7, alarms.Warn, "default", 60000))
	require.EqualValues(t, 1, written())
	require.True(t, nsutils.SnoozeAlarms(siteContext, 7, alarms.Urgent, "default", 60000))
	require.EqualValues(t, 2, written(), "the urgent ack snoozes the urgent low, as the high is snoozed")
	require.Equal(t, 2, events())
	left := db.MaxSnoozeTransitionsADay - written()
	for i := range left {
		require.NoError(t, controlDB.SnoozeAlarms(ctx, siteID, 100+i%5, []alarms.Type{alarms.Low}, now+i, now+i+1, alarms.ByNightscout, false),
			"a snooze of one alarm, of other identities each under its share, is written until the site has its most")
	}
	// The snoozes end, and the next check finds it, so the alarms alert again
	_, err = controlDB.CheckAlarming(ctx, siteID, 7, nil, alerting, now+2*time.Minute.Milliseconds())
	require.NoError(t, err)
	require.False(t, nsutils.SnoozeAlarms(siteContext, 7, alarms.Urgent, "default", 60000))
	require.Equal(t, 2, events(), "a refused ack is no event")
}
