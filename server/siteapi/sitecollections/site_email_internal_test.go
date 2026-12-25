package sitecollections

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/testutils"
)

// TestSitesShareTheServersEmailLimit checks the emails of every site together are limited, here to a burst of 2. A
// site is sent one email an hour, but anyone can make many sites, and each could send an email to any address every
// hour, using the server's email account up and sending spam from it. A save refused by the site's own hour spends none
// of the server's limit, and a save refused by the server's limit keeps and sends nothing.
func TestSitesShareTheServersEmailLimit(t *testing.T) {
	var sent atomic.Int32
	resend := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { sent.Add(1) }))
	t.Cleanup(resend.Close)
	testConfig, controlDB, first := testutils.NewControlDBWithSite(t)
	// The email link workflow sends with the control DB's config
	testConfig.ResendAPIKey, testConfig.ResendFrom, testConfig.ResendAPIURL = "re_key", "Nighttroop <hello@nt.example.com>", resend.URL
	t.Cleanup(func() { testConfig.ResendAPIKey, testConfig.ResendFrom, testConfig.ResendAPIURL = "", "", "" })
	cfg := *testConfig
	cfg.SiteEmailPerMinuteLimit, cfg.SiteEmailPerMinuteBurst = 1, 2
	cfg.RateLimiters = config.NewRateLimiters(cfg)
	sites := []*db.SiteCreateResult{first}
	for range 2 {
		site, err := controlDB.CreateSite(t.Context())
		require.NoError(t, err)
		sites = append(sites, site)
	}
	save := func(site *db.SiteCreateResult, email string) int {
		siteID := site.SiteDB.Subdomain
		_, siteModel, err := controlDB.GetSite(t.Context(), siteID)
		require.NoError(t, err)
		ctx := httputils.CreateSiteContext(context.Background(), &cfg, controlDB, site.SiteDB, siteModel, siteID, "", httputils.HTTPActionWrite, httputils.AcceptTypeJSON, httputils.ContentTypeJSON)
		ctx = httputils.SetIdentityModelInSiteContext(ctx, &controldb.SiteIdentity{SiteID: siteID, Name: consts.FIRST_ADMIN_NAME, Role: consts.IdentityRoleAdmin})
		w := httptest.NewRecorder()
		SaveSiteEmailHandler(w, httptest.NewRequest(http.MethodPost, "/settings/account/email", strings.NewReader(`{"email": "`+email+`"}`)).WithContext(ctx))
		return w.Code
	}
	emailOf := func(site *db.SiteCreateResult) *string {
		row, err := controlDB.Queries.GetSite(t.Context(), controldb.GetSiteParams{ID: site.SiteDB.Subdomain})
		require.NoError(t, err)
		return row.EmailEnc
	}

	// The first site's email is sent, and its next in the hour is refused by its own limit
	require.Equal(t, http.StatusOK, save(sites[0], "sam@example.com"))
	require.Equal(t, http.StatusTooManyRequests, save(sites[0], "pat@example.com"))
	require.Equal(t, int32(1), sent.Load())

	// That refusal spent none of the server's limit, so the second site's email is its burst's second
	require.Equal(t, http.StatusOK, save(sites[1], "sam@example.com"))
	require.Equal(t, int32(2), sent.Load())

	// The third site's is over the server's limit: refused, with nothing kept or sent
	require.Equal(t, http.StatusTooManyRequests, save(sites[2], "sam@example.com"))
	require.Equal(t, int32(2), sent.Load())
	require.Nil(t, emailOf(sites[2]))
}
