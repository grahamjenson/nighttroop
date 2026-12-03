package api_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/consts"
)

// The control DB takes any role, so the code is what stops one it does not know. An identity is not made with one:
// not by the site's API, and not by the one function that writes a role. And a row that has one all the same, as
// one a later version of the server wrote, can do nothing: it reads no data, changes none, and administers nothing.
func TestAnIdentityWithARoleTheCodeDoesNotKnowCanDoNothing(t *testing.T) {
	s := newEventsSite(t)
	q, ctx, siteID, owner := s.controlDB.Queries, t.Context(), s.site.SiteDB.Subdomain, consts.IdentityRole("owner")
	require.False(t, owner.Known())

	// The API refuses it, and so does the function under the API
	resp := s.request(consts.FIRST_ADMIN_NAME, consts.IdentityRoleAdmin, http.MethodPost, "/settings/identities", `{"name": "boss", "role": "owner"}`)
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	_, err := s.controlDB.CreateSiteIdentity(ctx, q, siteID, "boss", owner, nil)
	require.ErrorContains(t, err, "unknown role")
	_, err = q.GetSiteIdentity(ctx, controldb.GetSiteIdentityParams{SiteID: siteID, Name: "boss"})
	require.Error(t, err, "no identity was stored")

	// A row with the role, written past both
	require.NoError(t, q.CreateSiteIdentity(ctx, controldb.CreateSiteIdentityParams{SiteID: siteID, Name: "ghost", Role: owner,
		PasswordHash: "x", CreatedByIdentityName: "test"}))
	for _, refused := range []struct{ method, path, body string }{
		{http.MethodGet, "/data/glucose", ""},
		{http.MethodPost, "/data/glucose", `{"reading": 5.5, "reading_type": "sgv"}`},
		{http.MethodGet, "/summary", ""},
		{http.MethodGet, "/settings/identities", ""},
		{http.MethodPost, "/settings/identities", `{"name": "more", "role": "admin"}`},
		{http.MethodGet, "/settings/site", ""},
	} {
		resp := s.request("ghost", owner, refused.method, refused.path, refused.body)
		require.Contains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, resp.StatusCode, refused.method+" "+refused.path)
	}
	// Each role the code knows is one the checks decide for
	for _, role := range consts.IdentityRoles {
		require.True(t, role.Known(), role)
	}
}
