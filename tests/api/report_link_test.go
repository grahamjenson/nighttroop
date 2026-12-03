package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/server"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/testutils"
)

// This file is after nightscout_test.go by name, as the test config is loaded once, with the sign in limits TestNS sets.
//
// A site's admin gets a clinician a report link, which opens the printable report with no sign in. It is for that
// clinician, made only by an admin, works on its own site only, and stops working once the clinician's password is
// reset, or they are disabled or deleted. Where the server sends email, the site emails it, one each 5 minutes.
func TestReportLinkOpensTheReportWithNoSignIn(t *testing.T) {
	type email struct {
		Subject, Text string
		To            []string
	}
	var sent []email
	var lock sync.Mutex
	resend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var e email
		require.NoError(t, json.NewDecoder(r.Body).Decode(&e))
		lock.Lock()
		sent = append(sent, e)
		lock.Unlock()
	}))
	t.Cleanup(resend.Close)

	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	t.Cleanup(func() { cfg.ResendAPIKey, cfg.ResendFrom, cfg.ResendAPIURL = "", "", "" })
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

	_, err = controlDB.CreateSiteIdentity(ctx, controlDB.Queries, siteID, "doctor", consts.IdentityRoleClinician, nil)
	require.NoError(t, err)
	doctor, err := controlDB.Queries.GetSiteIdentity(ctx, controldb.GetSiteIdentityParams{SiteID: siteID, Name: "doctor"})
	require.NoError(t, err)
	linkPath := fmt.Sprintf("/settings/identities/%d/report-link", doctor.ID)
	adminRow, err := controlDB.Queries.GetSiteIdentity(ctx, controldb.GetSiteIdentityParams{SiteID: siteID, Name: "admin"})
	require.NoError(t, err)
	newLink := func() string {
		status, body := call("POST", siteID, linkPath, admin.Token, "")
		require.Equal(t, http.StatusOK, status, body)
		var made struct{ Result struct{ Link string } }
		require.NoError(t, json.Unmarshal([]byte(body), &made))
		require.Contains(t, made.Result.Link, siteID+".localhost")
		return made.Result.Link[strings.Index(made.Result.Link, "/report?"):]
	}

	// A link is only of a clinician: none for an admin
	status, _ := call("POST", siteID, fmt.Sprintf("/settings/identities/%d/report-link", adminRow.ID), admin.Token, "")
	require.Equal(t, http.StatusNotFound, status)

	// The link opens the printable report, with nothing to sign out of, and is not sent on or kept
	link := newLink()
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

	// It does not work on another site, or changed
	status, _ = call("GET", other.SiteDB.Subdomain, link, "", "")
	require.Equal(t, http.StatusUnauthorized, status)
	status, _ = call("GET", siteID, link+"x", "", "")
	require.Equal(t, http.StatusUnauthorized, status)

	// Resetting the clinician's password stops its links; a new one works
	status, _ = call("POST", siteID, fmt.Sprintf("/settings/identities/%d/password", doctor.ID), admin.Token, "")
	require.Equal(t, http.StatusOK, status)
	status, _ = call("GET", siteID, link, "", "")
	require.Equal(t, http.StatusUnauthorized, status, "after its password is reset")
	link = newLink()
	status, _ = call("GET", siteID, link, "", "")
	require.Equal(t, http.StatusOK, status)

	// Disabling the clinician stops it, and enabling it again lets it work
	require.NoError(t, controlDB.Queries.UpdateSiteIdentityEnabled(ctx, controldb.UpdateSiteIdentityEnabledParams{SiteID: siteID, ID: doctor.ID, Enabled: false}))
	status, _ = call("GET", siteID, link, "", "")
	require.Equal(t, http.StatusUnauthorized, status, "while it is disabled")
	require.NoError(t, controlDB.Queries.UpdateSiteIdentityEnabled(ctx, controldb.UpdateSiteIdentityEnabledParams{SiteID: siteID, ID: doctor.ID, Enabled: true}))
	status, _ = call("GET", siteID, link, "", "")
	require.Equal(t, http.StatusOK, status)

	// The site emails a link, to one address, only where the server sends email, one each 5 minutes
	emailPath := linkPath + "/email"
	status, _ = call("POST", siteID, emailPath, admin.Token, `{"email": "gp@example.com"}`)
	require.Equal(t, http.StatusBadRequest, status, "the server sends no email")
	cfg.ResendAPIKey, cfg.ResendFrom, cfg.ResendAPIURL = "re_key", "Nighttroop <hello@nt.example.com>", resend.URL
	status, _ = call("POST", siteID, emailPath, admin.Token, `{"email": "gp@example.com, other@example.com"}`)
	require.Equal(t, http.StatusBadRequest, status)
	status, body := call("POST", siteID, emailPath, admin.Token, `{"email": "gp@example.com"}`)
	require.Equal(t, http.StatusOK, status, body)
	require.Len(t, sent, 1)
	require.Equal(t, []string{"gp@example.com"}, sent[0].To)
	emailed := regexp.MustCompile(`/report\?token=\S+`).FindString(sent[0].Text)
	require.NotEmpty(t, emailed, sent[0].Text)
	status, _ = call("GET", siteID, emailed, "", "")
	require.Equal(t, http.StatusOK, status, "the emailed link works")
	status, _ = call("POST", siteID, emailPath, admin.Token, `{"email": "gp@example.com"}`)
	require.Equal(t, http.StatusTooManyRequests, status)
	require.Len(t, sent, 1)

	// Deleting the clinician stops its links
	require.NoError(t, controlDB.Queries.DeleteSiteIdentity(ctx, controldb.DeleteSiteIdentityParams{SiteID: siteID, ID: doctor.ID}))
	status, _ = call("GET", siteID, link, "", "")
	require.Equal(t, http.StatusUnauthorized, status, "once it is deleted")
}
