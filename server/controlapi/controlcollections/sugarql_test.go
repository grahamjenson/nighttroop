package controlcollections

import (
	"bytes"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/server/components/control_templ/control_sites_templ"
	"nighttroop.t1d.nz/utils/sugarql"
	"nighttroop.t1d.nz/utils/testutils"
)

// A rule asked of a site on the SugarQL page: its answer, its variables, what is wrong with it, the metrics it read,
// and the times it was true. The site has a reading each 5 minutes for an hour, 100 to 155 then 60, and a phone's
// status 10 minutes ago.
func TestARuleIsAskedOfASite(t *testing.T) {
	_, controlDB, created := testutils.NewControlDBWithSite(t)
	siteDB, site, err := controlDB.GetSite(t.Context(), created.SiteDB.Subdomain)
	require.NoError(t, err)
	now := time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)
	for n, mgdl := range []float64{100, 105, 110, 115, 120, 125, 130, 135, 140, 145, 150, 155, 60} {
		_, err := siteDB.Queries().CreateGlucoseReading(t.Context(), sitedb.CreateGlucoseReadingParams{ID: fmt.Sprint("r", n), Mgdl: mgdl, ReadingType: "sgv",
			OccurredAt: now.Add(time.Duration(n-12) * 5 * time.Minute).UnixMilli(), CreatedByIdentityName: "test"})
		require.NoError(t, err)
	}
	device, battery, charging := "phone", 15.0, false
	_, err = siteDB.Queries().CreateDeviceReport(t.Context(), sitedb.CreateDeviceReportParams{ID: "s", CreatedByDeviceName: &device, DeviceBatteryPercent: &battery,
		IsDeviceCharging: &charging, OccurredAt: now.Add(-10 * time.Minute).UnixMilli(), CreatedByIdentityName: "test"})
	require.NoError(t, err)

	tests := []struct {
		name    string
		query   url.Values
		truth   sugarql.Truth
		asked   bool
		issue   string
		vars    map[string]string
		metrics []string
		loaded  []string
		periods int
		parts   int
	}{
		{"with no rule, the first example", nil, sugarql.True, true, "", nil, []string{"glucose_reading"}, []string{"glucose_reading"}, 1, 1},
		{"a rule that is false", url.Values{"rule": {"glucose > 180"}}, sugarql.False, true, "", nil, []string{"glucose_reading"}, []string{"glucose_reading"}, 0, 1},
		{"a rule of two parts", url.Values{"rule": {"glucose < 72 and no glucose_reading >= 72 for 5m"}}, sugarql.True, true, "", nil, []string{"glucose_reading"}, []string{"glucose_reading"}, 1, 4},
		{"a variable has the site's setting of its name", url.Values{"rule": {"glucose < $low"}}, sugarql.True, true, "", map[string]string{"low": "72"}, []string{"glucose_reading"}, []string{"glucose_reading"}, 1, 1},
		{"a variable has the value it is given", url.Values{"rule": {"glucose < $low"}, "var.low": {"50"}}, sugarql.False, true, "", map[string]string{"low": "50"}, []string{"glucose_reading"}, []string{"glucose_reading"}, 0, 1},
		{"a variable with no value", url.Values{"rule": {"glucose < $mine"}}, 0, false, "no value for $mine", map[string]string{"mine": ""}, nil, nil, 0, 0},
		{"a value that is not one of its type", url.Values{"rule": {"glucose < $low"}, "var.low": {"5"}}, 0, false, "$low of 5 is outside glucose: 20 to 1000 mg/dL", map[string]string{"low": "5"}, nil, nil, 0, 0},
		{"a string that is not a rule", url.Values{"rule": {"glucose <"}}, 0, false, `a number is expected, not ""`, nil, nil, nil, 0, 0},
		{"a metric that is not one", url.Values{"rule": {"sugar < 5"}}, 0, false, `"sugar" is not a metric`, nil, nil, nil, 0, 0},
		{"a device's battery, with the device a variable", url.Values{"rule": {"last(battery{device=$device}) < 20"}, "var.device": {"phone"}}, sugarql.True, true, "", map[string]string{"device": "phone"},
			[]string{"battery"}, []string{"battery"}, 1, 1},
		{"asked at an earlier time", url.Values{"rule": {"glucose = 150"}, "at": {"2026-10-28T11:52"}}, sugarql.True, true, "", nil, []string{"glucose_reading"}, []string{"glucose_reading"}, 1, 1},
		{"asked of more hours", url.Values{"rule": {"glucose_reading in last 20m"}, "hours": {"500"}}, sugarql.True, true, "", nil, []string{"glucose_reading"}, []string{"glucose_reading"}, 1, 2},
		{"the hour reads nothing from the database", url.Values{"rule": {"hour = 12"}}, sugarql.True, true, "", nil, nil, nil, 1, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			page := SugarQLPage(t.Context(), siteDB.Queries(), site, tt.query, now)
			require.Equal(t, site.ID, page.SiteID)
			require.Len(t, page.Examples, len(sugarQLExamples))
			// Every alarm but the battery's, which has no device set
			require.Len(t, page.Alarms, 8)
			vars := map[string]string{}
			for _, variable := range page.Vars {
				vars[variable.Name] = variable.Value
			}
			if tt.vars != nil {
				require.Equal(t, tt.vars, vars)
			}
			if tt.issue != "" {
				require.NotEmpty(t, page.Issues)
				require.Contains(t, page.Issues[0].Message, tt.issue)
			} else {
				require.Empty(t, page.Issues)
			}
			require.Equal(t, tt.asked, page.Result != nil)
			if tt.asked {
				require.Equal(t, tt.truth, page.Result.Part.Truth)
				var metrics []string
				for _, metric := range page.Result.Metrics {
					metrics = append(metrics, metric.Name)
					require.NotEmpty(t, metric.Points, metric.Name)
				}
				require.Equal(t, tt.metrics, metrics)
				require.Equal(t, tt.loaded, page.Result.Loaded)
				require.Len(t, page.Result.Periods, tt.periods)
				require.True(t, page.Result.To.Equal(page.At))
			}
			// The page is drawn, with a row for each part of the rule
			var html bytes.Buffer
			require.NoError(t, control_sites_templ.SugarQL(page).Render(t.Context(), &html))
			require.Equal(t, tt.parts, bytes.Count(html.Bytes(), []byte(`id="control--sugarql--part--`)))
		})
	}
	// The most hours of data is 72, and with no time the rule is asked now
	page := SugarQLPage(t.Context(), siteDB.Queries(), site, url.Values{"hours": {"500"}}, now)
	require.Equal(t, sugarQLMaxHours, page.Hours)
	require.True(t, page.AtNow)
	require.False(t, SugarQLPage(t.Context(), siteDB.Queries(), site, url.Values{"at": {"2026-10-28T11:52"}}, now).AtNow)
	// Each example is a rule, and has a name on the page
	for _, rule := range sugarQLExamples {
		_, err := sugarql.Parse(rule)
		require.NoError(t, err, rule)
	}
}
