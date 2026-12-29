package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/security"
	"nighttroop.t1d.nz/utils/testutils"
)

// A signed in page or JSON response of a site or the control site says not to store it, so the browser's Back does not
// show a site's data again from its cache after a sign out. The pages before sign in, and static files, keep theirs.
func TestSignedInResponsesAreNotStored(t *testing.T) {
	config, controlDB, site := testutils.NewControlDBWithSite(t)
	handler := GetMainHandler(controlDB, config)
	siteHost := "http://" + site.SiteDB.Subdomain + ".localhost"
	siteJWT, _, err := config.Security.GenerateUserJWTToken(site.SiteDB.Subdomain, consts.FIRST_ADMIN_NAME, string(consts.IdentityRoleAdmin), 0)
	require.NoError(t, err)
	controlJWT, _, err := config.Security.GenerateControlJWTToken(consts.FIRST_ADMIN_NAME, string(consts.ControlRoleAdmin), 0)
	require.NoError(t, err)

	tests := []struct {
		name, url, cookie, token, accept string
		status                           int
		cacheControl                     string
	}{
		{name: "site summary page", url: siteHost + "/", cookie: security.SITE_TOKEN_COOKIE, token: siteJWT, accept: "text/html", status: http.StatusOK, cacheControl: "no-store"},
		{name: "site settings page", url: siteHost + "/settings/identities", cookie: security.SITE_TOKEN_COOKIE, token: siteJWT, accept: "text/html", status: http.StatusOK, cacheControl: "no-store"},
		{name: "site JSON", url: siteHost + "/data/glucose", cookie: security.SITE_TOKEN_COOKIE, token: siteJWT, accept: "application/json", status: http.StatusOK, cacheControl: "no-store"},
		{name: "control dashboard", url: "http://control.localhost/", cookie: security.CONTROL_TOKEN_COOKIE, token: controlJWT, accept: "text/html", status: http.StatusOK, cacheControl: "no-store"},
		{name: "site sign in page", url: siteHost + "/login", accept: "text/html", status: http.StatusOK, cacheControl: ""},
		{name: "site static file", url: siteHost + "/style_gen.css", accept: "text/css", status: http.StatusOK, cacheControl: "no-cache"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, tt.url, nil)
			r.RemoteAddr = "127.0.0.1:1234"
			r.Header.Set("Accept", tt.accept)
			if tt.token != "" {
				r.AddCookie(&http.Cookie{Name: tt.cookie, Value: tt.token})
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			require.Equal(t, tt.status, w.Code, w.Body.String())
			require.Equal(t, tt.cacheControl, w.Header().Get("Cache-Control"))
		})
	}
}
