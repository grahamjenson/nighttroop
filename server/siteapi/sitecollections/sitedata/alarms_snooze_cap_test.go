package sitedata

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/alarmsdb"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/apiutils"
)

// The Snooze button of a site that has its most snooze transitions of a day is refused as too many requests (429),
// not as a failure of the server, and writes nothing. The site's snoozes are of other identities, each under its share.
func TestSnoozeIsRefusedForASiteWithItsMostSnoozesOfADay(t *testing.T) {
	siteContext := summarySite(t)
	ctx, now := t.Context(), time.Now().UnixMilli()
	require.NoError(t, siteContext.ControlDB.WriteAlarms(ctx, func(q *alarmsdb.Queries) error {
		for i := range int64(db.MaxSnoozeTransitionsADay) {
			if _, err := db.SnoozeAlarms(ctx, q, siteContext.SiteID, 100+i%5, []alarms.Type{alarms.Low}, now-i-1, now, alarms.BySite); err != nil {
				return err
			}
		}
		return nil
	}))
	var refused *apiutils.HTTPError
	require.ErrorAs(t, (&AlarmsCollection{}).DeleteRow(ctx, nil, string(alarms.Low), siteContext), &refused)
	require.Equal(t, 429, refused.Status)
}
