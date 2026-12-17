package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/sql/livedb"
	"nighttroop.t1d.nz/utils/consts"
)

// The live DB takes any kind of connection, so the code is what keeps to those it knows. The site's API snoozes only
// an alarm that is active, so a type the code does not know, which no check makes active, is not found: no snooze is
// given for it.
func TestAnAlarmTypeTheCodeDoesNotKnowIsNotSnoozed(t *testing.T) {
	s := newEventsSite(t)
	live, ctx, siteID := s.controlDB.Live.Queries, t.Context(), s.site.SiteDB.Subdomain
	for _, id := range []string{"ketones", "low"} {
		resp := s.request(consts.FIRST_ADMIN_NAME, consts.IdentityRoleAdmin, http.MethodDelete, "/data/alarms/"+id, "")
		require.Equal(t, http.StatusNotFound, resp.StatusCode, id)
	}
	open, err := s.controlDB.OpenAlarmings(ctx, siteID)
	require.NoError(t, err)
	require.Empty(t, open, "no snooze was given")
	recorded, err := s.controlDB.SnoozeTransitions(ctx, siteID, 0, 1<<50, nil, 10)
	require.NoError(t, err)
	require.Empty(t, recorded, "no snooze transition was kept")

	// The DB refuses only no kind, or one too long
	for _, bad := range []string{"", strings.Repeat("t", 33)} {
		_, err := live.OpenConnection(ctx, livedb.OpenConnectionParams{SiteID: siteID, IdentityID: 1, Kind: bad, Collection: "glucose", Max: 10, IdentityMax: 10})
		require.Error(t, err)
	}
}
