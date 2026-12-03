package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/sql/livedb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/consts"
)

// The live DB takes any alarm type and any kind of connection, so the code is what keeps to those it knows. The site's
// API snoozes only an alarm that is active, so a type the code does not know, which no check makes active, is not
// found: nothing is kept in the live DB for it, and no alarm event is recorded.
func TestAnAlarmTypeTheCodeDoesNotKnowIsNotSnoozed(t *testing.T) {
	s := newEventsSite(t)
	live, ctx, siteID := s.controlDB.Live.Queries, t.Context(), s.site.SiteDB.Subdomain
	for _, id := range []string{"ketones", "low"} {
		resp := s.request(consts.FIRST_ADMIN_NAME, consts.IdentityRoleAdmin, http.MethodDelete, "/data/alarms/"+id, "")
		require.Equal(t, http.StatusNotFound, resp.StatusCode, id)
	}
	kept, err := live.SiteAlarms(ctx, livedb.SiteAlarmsParams{SiteID: siteID})
	require.NoError(t, err)
	require.Empty(t, kept, "no alarm was kept")
	recorded, err := s.site.SiteDB.Queries().AlarmEventsOfRange(ctx, sitedb.AlarmEventsOfRangeParams{To: 1 << 50, Limit: 10})
	require.NoError(t, err)
	require.Empty(t, recorded, "no alarm event was recorded")

	// The DB refuses only no type or kind, or one too long
	for _, bad := range []string{"", strings.Repeat("t", 33)} {
		require.Error(t, live.SnoozeAlarm(ctx, livedb.SnoozeAlarmParams{SiteID: siteID, IdentityID: 1, Type: alarms.Type(bad), Until: 1}))
		_, err := live.OpenConnection(ctx, livedb.OpenConnectionParams{SiteID: siteID, IdentityID: 1, Kind: bad, Collection: "glucose", Max: 10, IdentityMax: 10})
		require.Error(t, err)
	}
	require.NoError(t, live.SnoozeAlarm(ctx, livedb.SnoozeAlarmParams{SiteID: siteID, IdentityID: 1, Type: "ketones", Until: 1}))
}
