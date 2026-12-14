package server

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/testutils"
)

// sendFrom is a request to the main router as from ip, with its headers, and the answer
func sendFrom(handler http.Handler, method, url, ip string, headers map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, url, strings.NewReader(headers["body"]))
	r.RemoteAddr = "127.0.0.1:1234"
	r.Header.Set("X-Forwarded-For", ip)
	for name, value := range headers {
		if name != "body" {
			r.Header.Set(name, value)
		}
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

// POST /api/v1/site on the public host creates a site as POST /site does: the same fields in its answer, and the same
// refusals, from a country not allowed, with public site creation off, at MAX_SITES, with the disk full and over the
// rate limit
func TestCreateSiteV1AsUnversioned(t *testing.T) {
	asJSON := map[string]string{"Accept": "application/json"}
	var fields [][]string
	for _, path := range []string{"/site", "/api/v1/site"} {
		t.Run(path, func(t *testing.T) {
			testConfig, controlDB := testutils.NewControlDB(t)
			config := *testConfig
			limiters := *testConfig.RateLimiters
			config.RateLimiters = &limiters
			config.AllowedCountries = []string{"AU"}
			handler := GetMainHandler(controlDB, &config)
			const australia, newZealand = "139.130.4.5", "202.36.163.1"
			create := func(ip string) *httptest.ResponseRecorder {
				return sendFrom(handler, http.MethodPost, "http://localhost"+path+"?timezone=America/New_York&language=en-US", ip, asJSON)
			}
			setOn := func(on bool) {
				require.NoError(t, controlDB.Queries.UpdatePublicSiteCreation(t.Context(), controldb.UpdatePublicSiteCreationParams{PublicSiteCreation: on}))
			}

			created := create(australia)
			require.Equal(t, http.StatusOK, created.Code, created.Body.String())
			require.Equal(t, "application/json", created.Header().Get("Content-Type"))
			var site map[string]any
			require.NoError(t, json.Unmarshal(created.Body.Bytes(), &site))
			subdomain := site["site_subdomain"].(string)
			require.Equal(t, config.SiteURL(subdomain), site["url"])
			require.Equal(t, config.LinkURL(subdomain+".ns"), site["pwd_ns_url"])
			fields = append(fields, slices.Sorted(maps.Keys(site)))
			_, stored, err := controlDB.GetSite(t.Context(), subdomain)
			require.NoError(t, err)
			require.Contains(t, stored.SettingsJson, "America/New_York")
			sites := controlDB.GetNSitesDBs()

			refused := func(w *httptest.ResponseRecorder, status int, body string) {
				t.Helper()
				require.Equal(t, status, w.Code, w.Body.String())
				if strings.HasPrefix(body, "{") {
					require.JSONEq(t, body, w.Body.String())
				} else {
					require.Equal(t, body, w.Body.String())
				}
				require.Equal(t, sites, controlDB.GetNSitesDBs())
			}
			refused(create(newZealand), http.StatusForbidden, "Nighttroop is not available in your country\n")

			setOn(false)
			refused(create(australia), http.StatusForbidden, `{"error": "Creating sites is turned off"}`)
			setOn(true)

			controlDB.SetDiskFull(true)
			refused(create(australia), http.StatusInsufficientStorage, `{"error": "Full: the server's disk is nearly full"}`)
			controlDB.SetDiskFull(false)

			config.MaxSites = sites
			refused(create(australia), http.StatusTooManyRequests, `{"error": "Full: Too many sites"}`)
			config.MaxSites = sites + 2

			// Over the rate limit, Retry-After says the seconds to wait
			config.RateLimiters.SiteCreateLimiter = rate.NewLimiter(rate.Every(time.Minute), 1)
			require.Equal(t, http.StatusOK, create(australia).Code)
			sites++
			limited := create(australia)
			refused(limited, http.StatusTooManyRequests, `{"error": "Too many requests"}`)
			require.Contains(t, []string{"60", "61"}, limited.Header().Get("Retry-After"))

			// Only POST creates a site
			require.Equal(t, http.StatusMethodNotAllowed, sendFrom(handler, http.MethodGet, "http://localhost"+path, australia, asJSON).Code)
		})
	}
	require.Len(t, fields, 2)
	require.Equal(t, fields[0], fields[1], "v1 answers with the fields of POST /site")
	require.Equal(t, []string{"api_key", "backup_key", "pwd_ns_url", "pwd_nstoken", "read_only_nstoken", "site_subdomain", "totp_secret", "url"}, fields[1])
}

// v1 is JSON whatever the request accepts: a form from a page's htmx, which POST /site sends to the new site's welcome
// page, is answered with the new site, and a refusal is JSON too
func TestCreateSiteV1AlwaysAnswersJSON(t *testing.T) {
	config, controlDB := testutils.NewControlDB(t)
	handler := GetMainHandler(controlDB, config)
	asPage := map[string]string{"Accept": "text/html", "HX-Request": "true", "Content-Type": "application/x-www-form-urlencoded", "body": "timezone=UTC"}

	page := sendFrom(handler, http.MethodPost, "http://localhost/site", "10.0.0.1", asPage)
	require.Equal(t, http.StatusOK, page.Code)
	require.Contains(t, page.Header().Get("HX-Redirect"), "/welcome")
	require.Empty(t, page.Body.String())

	v1 := sendFrom(handler, http.MethodPost, "http://localhost/api/v1/site", "10.0.0.1", asPage)
	require.Equal(t, http.StatusOK, v1.Code, v1.Body.String())
	require.Empty(t, v1.Header().Get("HX-Redirect"))
	var site map[string]string
	require.NoError(t, json.Unmarshal(v1.Body.Bytes(), &site))
	require.NotEmpty(t, site["api_key"])

	require.NoError(t, controlDB.Queries.UpdatePublicSiteCreation(t.Context(), controldb.UpdatePublicSiteCreationParams{PublicSiteCreation: false}))
	off := sendFrom(handler, http.MethodPost, "http://localhost/api/v1/site", "10.0.0.1", asPage)
	require.Equal(t, http.StatusForbidden, off.Code)
	require.JSONEq(t, `{"error": "Creating sites is turned off"}`, off.Body.String())
}

// Nighttroop's /api/v1 is on the public host only, and Nightscout's /api/v1 on a site's Nightscout host only: neither
// host serves the other's, so /api/v1/site creates no site from a site's hosts, and Nightscout's v1 answers as it did
func TestV1DoesNotCollideWithNightscout(t *testing.T) {
	config, controlDB, site := testutils.NewControlDBWithSite(t)
	handler := GetMainHandler(controlDB, config)
	siteHost, nsHost := "http://"+site.SiteDB.Subdomain+".localhost", "http://"+site.SiteDB.Subdomain+".ns.localhost"
	sites := controlDB.GetNSitesDBs()
	send := func(method, url string) *httptest.ResponseRecorder {
		return sendFrom(handler, method, url, "10.0.0.1", map[string]string{"Accept": "application/json"})
	}
	token := "?token=" + site.PwdNSToken

	tests := []struct {
		name, method, url string
		status            int
		contains          string
	}{
		{"create site on a site's host", "POST", siteHost + "/api/v1/site", http.StatusUnauthorized, ""},
		{"create site on a site's Nightscout host, no token", "POST", nsHost + "/api/v1/site", http.StatusUnauthorized, ""},
		{"create site on a site's Nightscout host", "POST", nsHost + "/api/v1/site" + token, http.StatusBadRequest, "invalid collection"},
		{"create site on a site there is not", "POST", "http://zzzzzzzz.ns.localhost/api/v1/site", http.StatusGone, "site does not exist"},
		{"Nightscout's status", "GET", nsHost + "/api/v1/status.json" + token, http.StatusOK, `"apiEnabled":true`},
		{"Nightscout's entries", "GET", nsHost + "/api/v1/entries" + token, http.StatusOK, ""},
		{"Nightscout's versions", "GET", nsHost + "/api/v1/versions" + token, http.StatusOK, `"/api/v3"`},
		{"Nightscout's status on the public host", "GET", "http://localhost/api/v1/status.json", http.StatusNotFound, ""},
		{"Nightscout's entries on the public host", "POST", "http://localhost/api/v1/entries", http.StatusNotFound, ""},
		{"Nightscout's v3 on the public host", "GET", "http://localhost/api/v3/version", http.StatusNotFound, ""},
		{"v1's root on the public host", "GET", "http://localhost/api/v1", http.StatusNotFound, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := send(tt.method, tt.url)
			require.Equal(t, tt.status, w.Code, w.Body.String())
			require.Contains(t, w.Body.String(), tt.contains)
			require.NotContains(t, w.Body.String(), "api_key")
		})
	}
	require.Equal(t, sites, controlDB.GetNSitesDBs())
}
