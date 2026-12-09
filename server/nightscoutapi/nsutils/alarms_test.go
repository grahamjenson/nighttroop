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

	require.True(t, nsutils.SnoozeAlarms(siteContext, 7, alarms.Urgent, "default", 60000))
	require.Equal(t, 1, events())

	// The ack snoozed the 8 alarms of the default group
	written, err := controlDB.Alarms.Queries.CountSnoozeTransitionsSince(ctx, alarmsdb.CountSnoozeTransitionsSinceParams{SiteID: siteID})
	require.NoError(t, err)
	require.EqualValues(t, 8, written)
	require.NoError(t, controlDB.WriteAlarms(ctx, func(q *alarmsdb.Queries) error {
		for i := range db.MaxSnoozeTransitionsADay - written {
			if _, err := db.SnoozeAlarms(ctx, q, siteID, 7, []alarms.Type{alarms.Low}, now+i, now+i+1, alarms.ByNightscout); err != nil {
				return err
			}
		}
		return nil
	}), "a snooze of one alarm is written until the site has its most")
	require.False(t, nsutils.SnoozeAlarms(siteContext, 7, alarms.Urgent, "default", 60000))
	require.Equal(t, 1, events(), "a refused ack is no event")
}
