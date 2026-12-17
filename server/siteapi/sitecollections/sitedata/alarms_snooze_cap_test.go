package sitedata

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/apiutils"
)

// The Snooze button of a site that has its most snoozes of a day is refused as too many requests (429),
// not as a failure of the server, and writes nothing. The site's snoozes are of other identities, each under its share.
func TestSnoozeIsRefusedForASiteWithItsMostSnoozesOfADay(t *testing.T) {
	siteContext := summarySite(t)
	ctx, now := t.Context(), time.Now().UnixMilli()
	for i := range int64(db.MaxSnoozeTransitionsADay) {
		at := now - int64(db.MaxSnoozeTransitionsADay) + i
		require.NoError(t, siteContext.ControlDB.SnoozeAlarms(ctx, siteContext.SiteID, 100+i%5, []alarms.Type{alarms.Low}, at, now, alarms.BySite, false))
	}
	var refused *apiutils.HTTPError
	require.ErrorAs(t, (&AlarmsCollection{}).DeleteRow(ctx, nil, string(alarms.Low), siteContext), &refused)
	require.Equal(t, 429, refused.Status)
}
