package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/server"
	"nighttroop.t1d.nz/utils/testutils"
)

// This file is after nightscout_test.go by name, as the test config is loaded once, with the sign in limits TestNS sets.
//
// The Interventions report of a day older than the hot days, whose rows the server deleted once it was packaged, is
// made from its cold days: its records and their reasons from its events, and the glucose and IOB at each from its
// series, as it was while its rows were there.
func TestInterventionsOfPackagedDaysAreMadeFromColdDays(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	settle := db.PackagedSettle
	t.Cleanup(func() { cfg.RetentionDeleteRows, db.PackagedSettle = true, settle })
	router, q, ctx := server.GetMainHandler(controlDB, cfg), site.SiteDB.Queries(), t.Context()
	// While the server deletes no rows, a day older than the hot days is read from its rows, as it is before it is
	// packaged here. Where it deletes them, such a day is read only from its cold days, so it has no time in range
	// until it is packaged.
	cfg.RetentionDeleteRows = false
	host, day := site.SiteDB.Subdomain+".localhost", time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -40)
	call := func(path, token string) (int, map[string]any) {
		req := httptest.NewRequest(http.MethodGet, "http://"+host+path, strings.NewReader(""))
		req.Header.Set("Accept", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)
		var answer map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &answer)
		return rr.Code, answer
	}
	req := httptest.NewRequest(http.MethodPost, "http://"+host+"/login", strings.NewReader(`{"name": "admin", "password": "`+site.AdminPassword+`", "totp": "123123"}`))
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var signedIn struct{ Token string }
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &signedIn))

	// 40 days ago: a low at noon treated with carbs, and a high at 18:00 corrected with a dose, each with its reason,
	// the CGM's readings before each, and a loop's IOB at the dose
	for _, reading := range []struct {
		at   time.Duration
		mgdl float64
	}{{11*time.Hour + 50*time.Minute, 70}, {11*time.Hour + 55*time.Minute, 62}, {12 * time.Hour, 55}, {17*time.Hour + 55*time.Minute, 250}, {18 * time.Hour, 252}} {
		_, err := q.CreateGlucoseReading(ctx, sitedb.CreateGlucoseReadingParams{ID: reading.at.String(), Mgdl: reading.mgdl, ReadingType: "sgv", OccurredAt: day.Add(reading.at).UnixMilli(), CreatedByIdentityName: "phone"})
		require.NoError(t, err)
	}
	_, err := q.CreateFoodIntake(ctx, sitedb.CreateFoodIntakeParams{ID: "hypo", Carbs: new(15.0), Reason: new("low"), OccurredAt: day.Add(12 * time.Hour).UnixMilli(), CreatedByIdentityName: "phone"})
	require.NoError(t, err)
	_, err = q.CreateInsulinDose(ctx, sitedb.CreateInsulinDoseParams{ID: "correction", Dose: 2, Reason: new("high"), OccurredAt: day.Add(18 * time.Hour).UnixMilli(), CreatedByIdentityName: "phone"})
	require.NoError(t, err)
	_, err = q.CreateDeviceReport(ctx, sitedb.CreateDeviceReportParams{ID: "loop", LoopName: new("loop"), LoopIob: new(1.5), OccurredAt: day.Add(17*time.Hour + 58*time.Minute).UnixMilli(),
		CreatedByDeviceName: new("phone"), CreatedByIdentityName: "phone"})
	require.NoError(t, err)

	report := func() map[string]any {
		// The report is of a fortnight or a month: the fortnight that ends with the day has it
		status, answer := call("/reports/interventions/fortnight-"+day.Format(time.DateOnly), signedIn.Token)
		require.Equal(t, http.StatusOK, status, answer)
		return answer["result"].(map[string]any)
	}
	// seen is what the report shows of each intervention: what it was against, and the glucose, its fall and the IOB then
	seen := func(result map[string]any) [][]any {
		var shown [][]any
		for _, item := range result["items"].([]any) {
			i := item.(map[string]any)
			shown = append(shown, []any{i["id"], i["intervention"], i["reading"], i["falling"], i["iob"]})
		}
		return shown
	}
	before := report()
	require.Equal(t, []any{1.0, 1.0}, []any{before["low"], before["high"]})
	require.Len(t, seen(before), 2)
	require.Equal(t, []any{"correction", "high"}, seen(before)[0][:2])
	require.Equal(t, []any{"hypo", "low"}, seen(before)[1][:2])
	require.Equal(t, 1.5, seen(before)[0][4], "the loop's IOB at the dose")
	require.Equal(t, true, seen(before)[1][3], "glucose falling at the carbs")

	// The day is packaged, then its rows are deleted, as the server does once it has settled
	cfg.RetentionDeleteRows, db.PackagedSettle = true, 0
	for range 2 {
		_, err = controlDB.PackageSite(ctx, site.SiteDB.Subdomain)
		require.NoError(t, err)
	}
	food, err := q.AllFoodIntakes(ctx, sitedb.AllFoodIntakesParams{Limit: 10})
	require.NoError(t, err)
	require.Empty(t, food)
	doses, err := q.AllInsulinDoses(ctx, sitedb.AllInsulinDosesParams{Limit: 10})
	require.NoError(t, err)
	require.Empty(t, doses)

	// The report has the same interventions, each with the same glucose, fall and IOB, now from the cold days
	after := report()
	require.Equal(t, []any{1.0, 1.0}, []any{after["low"], after["high"]})
	require.Equal(t, seen(before), seen(after))
	require.Equal(t, before["days"], after["days"])
	require.Equal(t, before["hours"], after["hours"])
}
