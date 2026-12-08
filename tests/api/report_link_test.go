package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/server"
	"nighttroop.t1d.nz/utils/testutils"
)

// This file is after nightscout_test.go by name, as the test config is loaded once, with the sign in limits TestNS sets.
//
// A clinician's credentials, shown as it is created and as its password is reset, have a report link, which opens the
// printable report with no sign in. It works on its own site only, and stops working once the clinician's password is
// reset, or they are disabled or deleted. No other role has one.
func TestReportLinkOpensTheReportWithNoSignIn(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	router, ctx, siteID := server.GetMainHandler(controlDB, cfg), t.Context(), site.SiteDB.Subdomain
	other, err := controlDB.CreateSite(ctx)
	require.NoError(t, err)
	// call is a request to a site, as JSON with a token, or as a browser with none, and its status and body
	call := func(method, host, path, token, body string) (int, string) {
		req := httptest.NewRequest(method, "http://"+host+".localhost"+path, strings.NewReader(body))
		req.Header.Set("Accept", "text/html")
		if token != "" {
			req.Header.Set("Accept", "application/json")
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)
		return rr.Code, rr.Body.String()
	}
	_, signedIn := call("POST", siteID, "/login", "x", `{"name": "admin", "password": "`+site.AdminPassword+`", "totp": "123123"}`)
	var admin struct{ Token string }
	require.NoError(t, json.Unmarshal([]byte(signedIn), &admin))
	require.NotEmpty(t, admin.Token, signedIn)

	// linkOf is the report link of the credentials a site shows, from the site's own path
	linkOf := func(status int, answer string) (string, int64) {
		require.Equal(t, http.StatusOK, status/100*100, answer)
		var credentials struct {
			Result struct {
				ID         int64
				ReportLink *string `json:"report_link"`
			}
		}
		require.NoError(t, json.Unmarshal([]byte(answer), &credentials))
		if credentials.Result.ReportLink == nil {
			return "", credentials.Result.ID
		}
		link := *credentials.Result.ReportLink
		require.Contains(t, link, siteID+".localhost")
		return link[strings.Index(link, "/report?"):], credentials.Result.ID
	}

	// A user's credentials have no report link; a clinician's do
	user, _ := linkOf(call("POST", siteID, "/settings/identities", admin.Token, `{"name": "carer", "role": "user"}`))
	require.Empty(t, user)
	link, clinicianID := linkOf(call("POST", siteID, "/settings/identities", admin.Token, `{"name": "clinician", "role": "clinician"}`))
	require.NotEmpty(t, link)

	// The link opens the printable report, with nothing to sign out of, and is not sent on or kept
	req := httptest.NewRequest("GET", "http://"+siteID+".localhost"+link, nil)
	req.Header.Set("Accept", "text/html")
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), `id="site--print"`)
	require.NotContains(t, rr.Body.String(), `id="site--print--logout"`)
	require.Equal(t, "no-referrer", rr.Header().Get("Referrer-Policy"))
	require.Equal(t, "no-store", rr.Header().Get("Cache-Control"))
	require.Empty(t, rr.Header().Values("Set-Cookie"), "no sign in is kept")

	// The opening is a "Signed in" event of the clinician, after the admin's
	signIns := func() int {
		status, answer := call("GET", siteID, "/logs/events?type=signed_in", admin.Token, "")
		require.Equal(t, http.StatusOK, status, answer)
		var found struct{ Result struct{ Items []any } }
		require.NoError(t, json.Unmarshal([]byte(answer), &found))
		return len(found.Result.Items)
	}
	require.Equal(t, 2, signIns())

	// It does not work on another site, or changed
	status, _ := call("GET", other.SiteDB.Subdomain, link, "", "")
	require.Equal(t, http.StatusUnauthorized, status)
	status, _ = call("GET", siteID, link+"x", "", "")
	require.Equal(t, http.StatusUnauthorized, status)

	// Resetting the clinician's password stops its links; the new one its credentials show works
	reset, _ := linkOf(call("POST", siteID, fmt.Sprintf("/settings/identities/%d/password", clinicianID), admin.Token, ""))
	require.NotEmpty(t, reset)
	status, _ = call("GET", siteID, link, "", "")
	require.Equal(t, http.StatusUnauthorized, status, "after its password is reset")
	link = reset
	status, _ = call("GET", siteID, link, "", "")
	require.Equal(t, http.StatusOK, status)

	// Disabling the clinician stops it, and enabling it again lets it work
	require.NoError(t, controlDB.Queries.UpdateSiteIdentityEnabled(ctx, controldb.UpdateSiteIdentityEnabledParams{SiteID: siteID, ID: clinicianID, Enabled: false}))
	status, _ = call("GET", siteID, link, "", "")
	require.Equal(t, http.StatusUnauthorized, status, "while it is disabled")
	require.NoError(t, controlDB.Queries.UpdateSiteIdentityEnabled(ctx, controldb.UpdateSiteIdentityEnabledParams{SiteID: siteID, ID: clinicianID, Enabled: true}))
	status, _ = call("GET", siteID, link, "", "")
	require.Equal(t, http.StatusOK, status)

	// A request the report does not open for is no "Signed in" event, so such requests cannot fill the site's events:
	// a request for JSON, and a request the site's report limit refuses
	opened := signIns()
	status, _ = call("GET", siteID, link, "x", "")
	require.Equal(t, http.StatusNotFound, status, "the report has no JSON")
	cfg.RateLimiters.SiteReportPrintLimiter(siteID).SetBurst(0)
	status, _ = call("GET", siteID, link, "", "")
	require.Equal(t, http.StatusTooManyRequests, status)
	require.Equal(t, opened, signIns(), "only a report that opened is a sign in")

	// Deleting the clinician stops its links
	require.NoError(t, controlDB.Queries.DeleteSiteIdentity(ctx, controldb.DeleteSiteIdentityParams{SiteID: siteID, ID: clinicianID}))
	status, _ = call("GET", siteID, link, "", "")
	require.Equal(t, http.StatusUnauthorized, status, "once it is deleted")
}
