package server

import (
	"bytes"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/testutils"
)

// routerBodyCap is the 500 KB the routers once cut every body off at, under the server's own limits
const routerBodyCap = 500 * 1024

// A body up to MAX_REQUEST_BODY_BYTES is read by the router it is for, as an uploader's largest batch of readings is,
// and one over it is refused with 413, on the Nightscout API and on a site's pages
func TestRoutersReadABodyUpToTheLimit(t *testing.T) {
	config, controlDB, site := testutils.NewControlDBWithSite(t)
	handler := GetMainHandler(controlDB, config)
	subdomain := site.SiteDB.Subdomain

	send := func(url, contentType, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", url, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:1234"
		r.Header.Set("Content-Type", contentType)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}

	// The most readings an upload holds, each as Juggluco sends it
	const count = 5000
	entry := `{"type":"sgv","sgv":120,"date":%d,"dateString":%q,"device":"Juggluco 3MH01ABCDEF","direction":"Flat","delta":0.5,"rssi":100,"noise":1,"filtered":0,"unfiltered":0,"utcOffset":0,"sysTime":%q}`
	list := make([]string, 0, count)
	start := time.Now().Add(-count * time.Minute).Truncate(time.Minute)
	for i := range count {
		at := start.Add(time.Duration(i) * time.Minute).UTC()
		list = append(list, fmt.Sprintf(entry, at.UnixMilli(), at.Format(time.RFC3339), at.Format(time.RFC3339)))
	}
	body := "[" + strings.Join(list, ",") + "]"
	require.Greater(t, len(body), 2*routerBodyCap)
	require.Less(t, int64(len(body)), config.MaxRequestBodyBytes)

	entries := "http://" + subdomain + ".ns.localhost/api/v1/entries?token=" + site.PwdNSToken
	w := send(entries, "application/json", body)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	stored, err := site.SiteDB.Queries().GlucoseReadingTotals(t.Context())
	require.NoError(t, err)
	require.EqualValues(t, count, stored.Total, "every reading of the upload is stored")

	tooLarge := strings.Repeat(" ", int(config.MaxRequestBodyBytes)+1)
	require.Equal(t, http.StatusRequestEntityTooLarge, send(entries, "application/json", tooLarge).Code)
	login := "http://" + subdomain + ".localhost/login"
	require.Equal(t, http.StatusRequestEntityTooLarge, send(login, "application/x-www-form-urlencoded", tooLarge).Code)
}

// A control admin uploads a site DB larger than MAX_REQUEST_BODY_BYTES in place of an unavailable site's, and the
// site is served again with its data
func TestControlRouterReadsAnUploadedSiteDB(t *testing.T) {
	// Site DBs are files, as a server's are: a test's are in memory
	cfg := *testutils.GetTestServerConfig()
	cfg.Mode, cfg.DataDir = consts.Development, t.TempDir()
	config, ctx := &cfg, t.Context()
	controlDB, err := db.NewControlDB(ctx, config)
	require.NoError(t, err)
	t.Cleanup(func() { controlDB.Close() })
	require.NoError(t, controlDB.SeedDevAdmin(ctx))
	site, err := controlDB.CreateSite(ctx)
	require.NoError(t, err)
	handler, siteID := GetMainHandler(controlDB, config), site.SiteDB.Subdomain
	token, _, err := config.Security.GenerateControlJWTToken(consts.FIRST_ADMIN_NAME, string(consts.ControlRoleAdmin), 0)
	require.NoError(t, err)

	// A site DB with enough in it to be larger than every limit but an uploaded site DB's
	const readings = 20000
	tx, err := site.SiteDB.GetRawDB().BeginTx(ctx, nil)
	require.NoError(t, err)
	now, notes := time.Now(), strings.Repeat("n", 200)
	for i := range readings {
		_, err := site.SiteDB.QueriesWithTx(tx).CreateGlucoseReading(ctx, sitedb.CreateGlucoseReadingParams{ID: fmt.Sprintf("reading-%d", i),
			Mgdl: 120, ReadingType: "sgv", OccurredAt: now.Add(-time.Duration(i) * time.Minute).UnixMilli(), Notes: &notes, CreatedByIdentityName: "phone"})
		require.NoError(t, err)
	}
	require.NoError(t, tx.Commit())
	// Closes the DB, so its file holds all of it
	controlDB.MakeSiteUnavailable(siteID, db.UnavailableCannotOpen)
	siteDB, err := os.ReadFile(sitedb.GetPath(siteID, config))
	require.NoError(t, err)
	require.Greater(t, int64(len(siteDB)), config.MaxRequestBodyBytes)

	body := &bytes.Buffer{}
	form := multipart.NewWriter(body)
	part, err := form.CreateFormFile("db", siteID+".sqlite")
	require.NoError(t, err)
	_, err = part.Write(siteDB)
	require.NoError(t, err)
	require.NoError(t, form.Close())
	r := httptest.NewRequest(http.MethodPost, "http://control.localhost/sites/"+siteID+"/db", body)
	r.RemoteAddr = "127.0.0.1:1234"
	r.Header.Set("Content-Type", form.FormDataContentType())
	r.Header.Set("Accept", "application/json")
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Empty(t, controlDB.UnavailableSites(), "it is served again")

	uploaded, _, err := controlDB.GetSite(ctx, siteID)
	require.NoError(t, err)
	stored, err := uploaded.Queries().GlucoseReadingTotals(ctx)
	require.NoError(t, err)
	require.EqualValues(t, readings, stored.Total, "with the data of the DB uploaded")
}
