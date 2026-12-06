package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/sql/alarmsdb"
	"nighttroop.t1d.nz/data/sql/livedb"
	"nighttroop.t1d.nz/utils/consts"
)

// The alarms DB takes any alarm type, and the live DB any kind of connection, so the code is what keeps to those it
// knows. The site's API snoozes only an alarm that is active, so a type the code does not know, which no check makes
// active, is not found: no snooze is written for it.
func TestAnAlarmTypeTheCodeDoesNotKnowIsNotSnoozed(t *testing.T) {
	s := newEventsSite(t)
	live, ctx, siteID, q := s.controlDB.Live.Queries, t.Context(), s.site.SiteDB.Subdomain, s.controlDB.Alarms.Queries
	for _, id := range []string{"ketones", "low"} {
		resp := s.request(consts.FIRST_ADMIN_NAME, consts.IdentityRoleAdmin, http.MethodDelete, "/data/alarms/"+id, "")
		require.Equal(t, http.StatusNotFound, resp.StatusCode, id)
	}
	snoozes, err := q.SiteSnoozes(ctx, alarmsdb.SiteSnoozesParams{SiteID: siteID})
	require.NoError(t, err)
	require.Empty(t, snoozes, "no snooze was written")
	recorded, err := q.SnoozeTransitionsOfRange(ctx, alarmsdb.SnoozeTransitionsOfRangeParams{SiteID: siteID, To: 1 << 50, Limit: 10})
	require.NoError(t, err)
	require.Empty(t, recorded, "no snooze transition was written")

	// The DB refuses only no type or kind, or one too long
	for _, bad := range []string{"", strings.Repeat("t", 33)} {
		require.Error(t, q.UpsertSnooze(ctx, alarmsdb.UpsertSnoozeParams{SiteID: siteID, IdentityID: 1, AlarmType: bad, State: "snoozed", TransitionID: "t", Since: 1, Until: 2}))
		_, err := live.OpenConnection(ctx, livedb.OpenConnectionParams{SiteID: siteID, IdentityID: 1, Kind: bad, Collection: "glucose", Max: 10, IdentityMax: 10})
		require.Error(t, err)
	}
	require.NoError(t, q.UpsertSnooze(ctx, alarmsdb.UpsertSnoozeParams{SiteID: siteID, IdentityID: 1, AlarmType: "ketones", State: "snoozed", TransitionID: "t", Since: 1, Until: 2}))
}
