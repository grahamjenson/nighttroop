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

// The check of a new site's TOTP code needs no sign in, on the public site and on a site, so it reads only the first
// 1024 bytes of its form: a code and a secret after them are not checked.
func TestTOTPCheckReadsOnlyTheStartOfItsForm(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	router := server.GetMainHandler(controlDB, cfg)
	form := url.Values{"site": {site.SiteDB.Subdomain}, "totp": {"123123"}, "secret": {"FakeTOTPSecretForDevOnly"}}.Encode()

	for _, host := range []string{"localhost", site.SiteDB.Subdomain + ".localhost"} {
		for _, test := range []struct{ name, body, shows string }{
			{"a form of its three fields", form, "public--totp-checked"},
			{"its fields after 1024 bytes", "pad=" + strings.Repeat("a", 1024) + "&" + form, "public--totp-failed"},
		} {
			t.Run(host+" "+test.name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodPost, "http://"+host+"/site/totp", strings.NewReader(test.body))
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				rr := httptest.NewRecorder()
				router.ServeHTTP(rr, req)
				require.Equal(t, http.StatusOK, rr.Code)
				require.Contains(t, rr.Body.String(), test.shows)
			})
		}
	}
}
