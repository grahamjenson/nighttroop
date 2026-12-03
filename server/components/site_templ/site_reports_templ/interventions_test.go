package site_reports_templ

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/server/components/css"
)

// The Interventions report's charts are drawn in the AGP graph's colours: its tints below and above the range, and
// its in range green for the time in range. A day with no glucose has no point of time in range, and
// tapping a day opens its report. The hours chart has the profile's basal at each hour, and its sensitivity, carb
// ratio and low target hidden until their key is tapped.
func TestInterventionsChartsHaveTheAGPGraphsColours(t *testing.T) {
	report := &sitemodels.Interventions{
		Days: []*sitemodels.InterventionDay{{Date: "2026-01-30", TimeInRange: new(72.5), Low: 1}, {Date: "2026-01-31", High: 2}},
	}
	for hour := range int64(24) {
		report.Hours = append(report.Hours, &sitemodels.InterventionHour{Hour: hour, Profile: &sitemodels.ProfileThen{Basal: new(0.8), CarbRatio: new(10.0)}})
	}
	report.Hours[7].Low = 3
	report.Hours[23].Profile = nil
	hours := hoursChart(t.Context(), report).RenderSnippet().Option
	// The AGP graph's tints of below and above the range
	require.Contains(t, hours, `"color":"`+css.Colour("glucose-low")+`","opacity":0.5`)
	require.Contains(t, hours, `"color":"`+css.Colour("glucose-high")+`","opacity":0.5`)
	require.Contains(t, hours, `"value":3`)
	require.Contains(t, hours, `"value":0.8`)
	require.Contains(t, hours, `"step":"middle"`)
	require.Contains(t, hours, `"selected":{"Basal (U/hr)":true,"Carb ratio (g/U)":false,"Low target ()":false,"Sensitivity (/U)":false}`)
	days := daysChart(t.Context(), report, true).RenderSnippet()
	require.Contains(t, days.Option, `"color":"`+css.Colour("report-in-range")+`"`)
	require.Contains(t, days.Option, `"value":72.5`)
	require.Contains(t, days.Option, `"value":"-"`)
	require.Contains(t, days.Option, `"max":100`)
	require.True(t, strings.Contains(days.Script, "'/reports/interventions/day-2026-01-30','/reports/interventions/day-2026-01-31'"))
	// Printed, a day opens nothing
	require.NotContains(t, daysChart(t.Context(), report, false).RenderSnippet().Script, "/reports/interventions/day-")
}
