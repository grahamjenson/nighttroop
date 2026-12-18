package publicapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/testutils"
)

// TestWelcome checks a site created from the home page opens its welcome page on its own address, with an ID after the
// # that shows its credentials once, and only on that site
func TestWelcome(t *testing.T) {
	cfg, controlDB := testutils.NewControlDB(t)
	w, create := httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/site", nil)
	create.Header.Set("Accept", "text/html")
	POSTCreateSiteHandler(controlDB, cfg)(w, create)
	require.Equal(t, http.StatusOK, w.Code)
	require.Empty(t, w.Body.String(), "the credentials are not shown on the home page")
	page, id, found := strings.Cut(w.Header().Get("HX-Redirect"), "#")
	require.True(t, found)
	siteURL := strings.TrimSuffix(page, "/welcome")
	siteID := strings.Split(strings.TrimPrefix(siteURL, "http://"), ".")[0]
	require.Equal(t, cfg.SiteURL(siteID)+"/welcome", page)

	show := func(site string) string {
		r := httptest.NewRequest(http.MethodPost, "/welcome", strings.NewReader(url.Values{"id": {id}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r = r.WithContext(httputils.CreateSiteContext(r.Context(), cfg, controlDB, nil, nil, site, "", 0, 0, ""))
		w := httptest.NewRecorder()
		POSTWelcomeHandler(cfg)(w, r)
		require.Equal(t, http.StatusOK, w.Code)
		return w.Body.String()
	}
	gone := "These credentials have already been shown"

	// Another site does not show them, nor use them up
	require.Contains(t, show("othersit"), gone)
	shown := show(siteID)
	require.Contains(t, shown, "Backup key")
	require.Contains(t, shown, siteID+":")
	require.Contains(t, show(siteID), gone)
}

// TestRecoverWelcome checks a recovery from the recover page shows the new credentials on the site's own address, as a
// new site's are, once and only on that site, and never on the recover page
func TestRecoverWelcome(t *testing.T) {
	cfg, controlDB := testutils.NewControlDB(t)
	w, create := httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/site", nil)
	create.Header.Set("Accept", "application/json")
	POSTCreateSiteHandler(controlDB, cfg)(w, create)
	require.Equal(t, http.StatusOK, w.Code)
	var site CreateUserResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &site))

	form := url.Values{"site_id": {site.SiteSubdomain}, "backup_key": {site.BackupKey}}.Encode()
	recover := httptest.NewRequest(http.MethodPost, "/recover", strings.NewReader(form))
	recover.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = httptest.NewRecorder()
	POSTRecoverSiteHandler(controlDB, cfg)(w, recover)
	require.Equal(t, http.StatusOK, w.Code)
	require.Empty(t, w.Body.String(), "the credentials are not shown on the recover page")
	page, id, found := strings.Cut(w.Header().Get("HX-Redirect"), "#")
	require.True(t, found)
	require.Equal(t, cfg.SiteURL(site.SiteSubdomain)+"/welcome", page)

	show := func(siteID string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/welcome", strings.NewReader(url.Values{"id": {id}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r = r.WithContext(httputils.CreateSiteContext(r.Context(), cfg, controlDB, nil, nil, siteID, "", 0, 0, ""))
		w := httptest.NewRecorder()
		POSTWelcomeHandler(cfg)(w, r)
		require.Equal(t, http.StatusOK, w.Code)
		return w
	}
	gone := "These credentials have already been shown"

	// Another site does not show them, nor use them up; the site shows its new backup key, not the one used, once,
	// and lets the browser shown them add the admin a passkey in place of the ones the recovery removed
	require.Contains(t, show("othersit").Body.String(), gone)
	shown := show(site.SiteSubdomain)
	require.Equal(t, "no-store", shown.Header().Get("Cache-Control"))
	require.Contains(t, shown.Body.String(), site.SiteSubdomain+":")
	require.NotContains(t, shown.Body.String(), site.BackupKey)
	require.Contains(t, shown.Body.String(), "public--passkey-login-button")
	require.NotEmpty(t, shown.Result().Cookies())
	require.Contains(t, show(site.SiteSubdomain).Body.String(), gone)
}

// A site ID and backup key pasted with spaces or new lines around them, and a site ID a phone gave capitals, recover
// the site as the ID and key alone do, and a key that is not the site's is still refused
func TestRecoverTakesAPastedSiteIDAndKey(t *testing.T) {
	cfg, controlDB := testutils.NewControlDB(t)
	ips := 0
	for name, pasted := range map[string]func(siteID, key string) (string, string, int){
		"as shown": func(siteID, key string) (string, string, int) { return siteID, key, http.StatusOK },
		"spaces around": func(siteID, key string) (string, string, int) {
			return " " + siteID + " ", "  " + key + " ", http.StatusOK
		},
		"new lines around": func(siteID, key string) (string, string, int) {
			return siteID + "\n", "\t" + key + "\r\n", http.StatusOK
		},
		"capitals in the ID": func(siteID, key string) (string, string, int) {
			return strings.ToUpper(siteID[:1]) + siteID[1:], key, http.StatusOK
		},
		"capitals in the key": func(siteID, key string) (string, string, int) {
			return siteID, strings.ToUpper(key), http.StatusUnauthorized
		},
		"a space in the key": func(siteID, key string) (string, string, int) {
			return siteID, key[:len(key)-4] + " " + key[len(key)-4:], http.StatusUnauthorized
		},
	} {
		t.Run(name, func(t *testing.T) {
			site, err := controlDB.CreateSite(t.Context())
			require.NoError(t, err)
			siteID, key, want := pasted(site.SiteDB.Subdomain, site.BackupPassword)
			recover := httptest.NewRequest(http.MethodPost, "/recover", strings.NewReader(url.Values{"site_id": {siteID}, "backup_key": {key}}.Encode()))
			recover.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			// Each from its own IP, as an IP has only a few attempts
			ips++
			recover.RemoteAddr = "10.2.0." + strconv.Itoa(ips) + ":1234"
			recover = recover.WithContext(httputils.WithClientIP(recover))
			w := httptest.NewRecorder()
			POSTRecoverSiteHandler(controlDB, cfg)(w, recover)
			require.Equal(t, want, w.Code)
			if want == http.StatusOK {
				require.True(t, strings.HasPrefix(w.Header().Get("HX-Redirect"), cfg.SiteURL(site.SiteDB.Subdomain)+"/welcome#"))
			}
		})
	}
}

// The welcome form needs no sign in, so it reads only the first 1024 bytes of its form: an ID after them is not read,
// so the credentials are not shown, nor used up
func TestWelcomeReadsOnlyTheStartOfItsForm(t *testing.T) {
	cfg, controlDB := testutils.NewControlDB(t)
	w, create := httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/site", nil)
	create.Header.Set("Accept", "text/html")
	POSTCreateSiteHandler(controlDB, cfg)(w, create)
	require.Equal(t, http.StatusOK, w.Code)
	page, id, found := strings.Cut(w.Header().Get("HX-Redirect"), "#")
	require.True(t, found)
	siteID := strings.Split(strings.TrimPrefix(page, "http://"), ".")[0]

	show := func(body string) string {
		r := httptest.NewRequest(http.MethodPost, "/welcome", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r = r.WithContext(httputils.CreateSiteContext(r.Context(), cfg, controlDB, nil, nil, siteID, "", 0, 0, ""))
		w := httptest.NewRecorder()
		POSTWelcomeHandler(cfg)(w, r)
		require.Equal(t, http.StatusOK, w.Code)
		return w.Body.String()
	}
	form := url.Values{"id": {id}}.Encode()
	require.Contains(t, show("pad="+strings.Repeat("a", 1024)+"&"+form), "These credentials have already been shown")
	require.Contains(t, show(form), "Backup key")
}
