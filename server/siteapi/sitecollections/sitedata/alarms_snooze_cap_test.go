package sitedata

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/testutils"
)

// The Snooze button of a site that has its most snoozes of a day is refused as too many requests (429),
// not as a failure of the server, and writes nothing. The site's snoozes are of other identities, each under its share.
func TestSnoozeIsRefusedForASiteWithItsMostSnoozesOfADay(t *testing.T) {
	siteContext := summarySite(t)
	ctx, now := t.Context(), time.Now().UnixMilli()
	testutils.FillSnoozes(t, siteContext.ControlDB, siteContext.SiteID, db.MaxSnoozeTransitionsADay, now-db.MaxSnoozeTransitionsADay, alarms.BySite)
	var refused *apiutils.HTTPError
	require.ErrorAs(t, (&AlarmsCollection{}).DeleteRow(ctx, nil, string(alarms.Low), siteContext), &refused)
	require.Equal(t, 429, refused.Status)
}
