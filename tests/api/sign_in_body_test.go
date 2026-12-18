package api_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/server"
	"nighttroop.t1d.nz/utils/testutils"
)

// This file is after nightscout_test.go by name, as the test config is loaded once, with the sign in limits TestNS sets.
//
// A control and a site sign in need no sign in, and are read before the limit on attempts, so each reads only the first
// 1024 bytes of its body, as the recover forms do: right credentials after them are not read, so they do not sign in.
func TestSignInReadsOnlyTheStartOfItsBody(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	router := server.GetMainHandler(controlDB, cfg)
	pad := strings.Repeat("a", 1024)
	control := `"name": "admin", "password": "password", "totp": "123123"}`
	siteAdmin := `"name": "admin", "password": "` + site.AdminPassword + `", "totp": "123123"}`
	siteForm := url.Values{"name": {"admin"}, "password": {site.AdminPassword}}.Encode()

	for _, test := range []struct {
		name, host, accept, contentType, body string
		status                                int
	}{
		{"control as JSON", "control", "application/json", "application/json", `{` + control, http.StatusOK},
		{"control as JSON after 1024 bytes", "control", "application/json", "application/json", `{"pad": "` + pad + `", ` + control, http.StatusUnauthorized},
		{"control as a form after 1024 bytes", "control", "text/html", "application/x-www-form-urlencoded", "pad=" + pad + "&name=admin&password=password&totp=123123", http.StatusUnauthorized},
		{"site as JSON", site.SiteDB.Subdomain, "application/json", "application/json", `{` + siteAdmin, http.StatusOK},
		{"site as JSON after 1024 bytes", site.SiteDB.Subdomain, "application/json", "application/json", `{"pad": "` + pad + `", ` + siteAdmin, http.StatusUnauthorized},
		{"site as a form", site.SiteDB.Subdomain, "text/html", "application/x-www-form-urlencoded", siteForm, http.StatusOK},
		{"site as a form after 1024 bytes", site.SiteDB.Subdomain, "text/html", "application/x-www-form-urlencoded", "pad=" + pad + "&" + siteForm, http.StatusUnauthorized},
	} {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "http://"+test.host+".localhost/login", strings.NewReader(test.body))
			req.Header.Set("Accept", test.accept)
			req.Header.Set("Content-Type", test.contentType)
			rr := httptest.NewRecorder()
			router.ServeHTTP(rr, req)
			require.Equal(t, test.status, rr.Code, rr.Body.String())
		})
	}
}
