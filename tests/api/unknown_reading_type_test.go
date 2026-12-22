package api_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/glucose"
)

// The site DB takes any reading type, so the code is what stops one it does not know. The site's API adds no reading
// with one. And a row that has one all the same, as one a later version of the server wrote, does no harm: it is
// never glucose to the summary, to an alarm, to a cold day's CGM series, or to a Nightscout follower or loop.
func TestAReadingOfATypeTheCodeDoesNotKnowIsNotGlucose(t *testing.T) {
	s := newEventsSite(t)
	q, ctx, now := s.site.SiteDB.Queries(), t.Context(), time.Now().Truncate(time.Second)
	admin := func(method, path, body string) (int, string) {
		resp := s.request(consts.FIRST_ADMIN_NAME, consts.IdentityRoleAdmin, method, path, body)
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, string(raw)
	}
	require.False(t, consts.ReadingType("cal").Known())
	for _, readingType := range consts.ReadingTypes {
		require.True(t, readingType.Known(), readingType)
		require.NoError(t, consts.CheckReadingType(string(readingType)))
	}

	// The API refuses it, and a treatment's, which only its treatment adds
	for _, readingType := range []string{"cal", "SGV", "treatment"} {
		status, _ := admin(http.MethodPost, "/data/glucose", `{"reading": 5.5, "reading_type": "`+readingType+`"}`)
		require.Equal(t, http.StatusBadRequest, status, readingType)
	}
	rows, err := q.SearchGlucoseReadings(ctx, sitedb.SearchGlucoseReadingsParams{Limit: 10})
	require.NoError(t, err)
	require.Empty(t, rows, "no reading was stored")

	// A CGM reading, and a newer row of the unknown type, written past the API. The DB refuses only no type, or one
	// too long.
	reading := func(id, readingType string, mgdl float64, at time.Time) error {
		_, err := q.CreateGlucoseReading(ctx, sitedb.CreateGlucoseReadingParams{ID: id, Mgdl: mgdl, ReadingType: readingType,
			OccurredAt: at.UnixMilli(), CreatedByIdentityName: "later"})
		return err
	}
	require.NoError(t, reading("cgm", "sgv", 110, now.Add(-4*time.Minute)))
	require.NoError(t, reading("unknown", "cal", 300, now.Add(-time.Minute)))
	require.Error(t, reading("none", "", 300, now))
	require.Error(t, reading("long", strings.Repeat("t", 33), 300, now))

	// The site's Glucose page lists the row, with its type as it is, so a person can see and delete it
	status, body := admin(http.MethodGet, "/data/glucose", "")
	require.Equal(t, http.StatusOK, status)
	require.Contains(t, body, `"reading_type":"cal"`)

	// The summary's current glucose is the CGM's, and its readings do not have the row
	status, body = admin(http.MethodGet, "/summary", "")
	require.Equal(t, http.StatusOK, status)
	var summary struct {
		Result struct {
			Items []struct {
				CurrentGlucose struct {
					ID string `json:"id"`
				} `json:"current_glucose"`
				GlucoseReadings []struct {
					ID string `json:"id"`
				} `json:"glucose_readings"`
			} `json:"items"`
		} `json:"result"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &summary))
	require.Len(t, summary.Result.Items, 1)
	require.Equal(t, "cgm", summary.Result.Items[0].CurrentGlucose.ID)
	for _, shown := range summary.Result.Items[0].GlucoseReadings {
		require.Equal(t, "cgm", shown.ID)
	}
	all, err := q.SearchGlucoseReadings(ctx, sitedb.SearchGlucoseReadingsParams{Limit: 10})
	require.NoError(t, err)
	require.Len(t, all, 2)
	cleaned := glucose.CleanReadings(all)
	require.Len(t, cleaned, 1, "the row is no reading to a summary or a series")
	require.Equal(t, "cgm", cleaned[0].Row.ID)

	// No alarm reads it, and no cold day's CGM series packages it or deletes it
	alarm, err := q.CGMReadingsBefore(ctx, sitedb.CGMReadingsBeforeParams{End: now.UnixMilli(), Minutes: 60, Limit: 10})
	require.NoError(t, err)
	require.Len(t, alarm, 1)
	require.Equal(t, "cgm", alarm[0].ID)
	day, err := q.CGMReadingsOfDay(ctx, sitedb.CGMReadingsOfDayParams{From: now.Add(-time.Hour).UnixMilli(), To: now.Add(time.Hour).UnixMilli()})
	require.NoError(t, err)
	require.Len(t, day, 1)
	require.Equal(t, "cgm", day[0].ID)

	// Nightscout gives it as an entry of its type with no sgv and no mbg, as it gives a cal, so no follower or loop
	// takes it for glucose
	resp, err := s.client.Get("http://" + s.site.SiteDB.Subdomain + ".ns.localhost/api/v1/entries.json?count=10&token=" + s.site.PwdNSToken)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var entries []map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&entries))
	require.Len(t, entries, 2)
	require.Equal(t, "cal", entries[0]["type"])
	require.NotContains(t, entries[0], "sgv")
	require.NotContains(t, entries[0], "mbg")
	require.Equal(t, "sgv", entries[1]["type"])
	require.EqualValues(t, 110, entries[1]["sgv"])
}
