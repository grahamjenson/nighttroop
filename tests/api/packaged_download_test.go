package api_test

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/server"
	"nighttroop.t1d.nz/utils/testutils"
)

// A site's admin downloads its cold days as CSV: each value of a series and each event, with its kind and UTC time, the
// oldest first, for the kind and the days of the filter. Only an admin can, and only a few times a minute.
func TestColdStorageIsDownloadedAsCSV(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	router, q, ctx := server.GetMainHandler(controlDB, cfg), site.SiteDB.Queries(), t.Context()
	host, day := site.SiteDB.Subdomain+".localhost", time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -3)
	get := func(host, path, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "http://"+host+path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)
		return rr
	}
	login := httptest.NewRequest("POST", "http://"+host+"/login", strings.NewReader(`{"name": "admin", "password": "`+site.AdminPassword+`", "totp": "123123"}`))
	login.Header.Set("Accept", "application/json")
	login.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, login)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var signedIn struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &signedIn))

	// Two readings of a day, one of the day after, and a meal on the first
	for id, at := range map[string]time.Duration{"r0": 5 * time.Minute, "r1": 12 * time.Hour, "r2": 24 * time.Hour} {
		_, err := q.CreateGlucoseReading(ctx, sitedb.CreateGlucoseReadingParams{ID: id, Mgdl: 100 + float64(at/time.Hour), ReadingType: "sgv", OccurredAt: day.Add(at).UnixMilli(), CreatedByIdentityName: "phone"})
		require.NoError(t, err)
	}
	_, err := q.CreateFoodIntake(ctx, sitedb.CreateFoodIntakeParams{ID: "meal", Carbs: new(45.0), Notes: new("Pasta, with cheese"), OccurredAt: day.Add(13 * time.Hour).UnixMilli(), CreatedByIdentityName: "phone"})
	require.NoError(t, err)
	_, err = controlDB.TruncateSite(ctx, site.SiteDB.Subdomain)
	require.NoError(t, err)

	lines := func(path string) [][]string {
		rr := get(host, path, signedIn.Token)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		require.Equal(t, "text/csv; charset=utf-8", rr.Header().Get("Content-Type"))
		require.Contains(t, rr.Header().Get("Content-Disposition"), `attachment; filename="`+site.SiteDB.Subdomain+`-cold-storage.csv"`)
		records, err := csv.NewReader(rr.Body).ReadAll()
		require.NoError(t, err)
		require.Equal(t, []string{"kind", "time_utc", "value", "event"}, records[0])
		return records[1:]
	}
	stamp := func(at time.Duration) string { return day.Add(at).Format(time.RFC3339) }

	// One download of every kind, as a site has only a few a minute: each kind's lines are the oldest first
	of := func(all [][]string, kind string) (kept [][]string) {
		for _, line := range all {
			if line[0] == kind {
				kept = append(kept, line)
			}
		}
		return kept
	}
	all := lines("/cold-storage/download")
	// The glucose, each value at the time its step starts
	require.Equal(t, [][]string{{"glucose", stamp(5 * time.Minute), "100", ""}, {"glucose", stamp(12 * time.Hour), "112", ""}, {"glucose", stamp(24 * time.Hour), "124", ""}}, of(all, "glucose"))
	// The carbs are a value, and the meal an event with its kept columns as JSON, commas and all
	require.Equal(t, [][]string{{"carbs", stamp(13 * time.Hour), "45", ""}}, of(all, "carbs"))
	events := of(all, "events")
	require.Len(t, events, 1)
	require.Equal(t, []string{"events", stamp(13 * time.Hour), ""}, events[0][:3])
	var meal map[string]any
	require.NoError(t, json.Unmarshal([]byte(events[0][3]), &meal))
	require.Equal(t, []any{"food_intakes", 45.0, "Pasta, with cheese"}, []any{meal["k"], meal["carbs"], meal["notes"]})
	// Only a kind, and only the days before a date
	filtered := lines("/cold-storage/download?kind=glucose&date_lt=" + day.AddDate(0, 0, 1).Format(time.DateOnly))
	require.Equal(t, of(all, "glucose")[:2], filtered)

	// A date that is not a day is refused, as is one who is not signed in, and too many downloads in a minute
	require.Equal(t, http.StatusBadRequest, get(host, "/cold-storage/download?date_gt=2026-13-01", signedIn.Token).Code)
	require.Contains(t, []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusSeeOther, http.StatusFound}, get(host, "/cold-storage/download", "").Code)
	limited := false
	for range cfg.SiteDownloadPerMinuteBurst + 1 {
		limited = limited || get(host, "/cold-storage/download?kind=glucose", signedIn.Token).Code == http.StatusTooManyRequests
	}
	require.True(t, limited, "the downloads of a minute are limited")
}
