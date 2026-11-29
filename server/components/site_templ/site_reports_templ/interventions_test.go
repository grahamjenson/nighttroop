package site_reports_templ

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/models/sitemodels"
)

// The Interventions report's charts are drawn in the AGP report's colours: against a low as its low, against a high
// as its high, and the time in range as its in range. A day with no glucose has no point of time in range, and
// tapping a day opens its report.
func TestInterventionsChartsHaveTheAGPColours(t *testing.T) {
	report := &sitemodels.Interventions{
		Days: []*sitemodels.InterventionDay{{Date: "2026-01-30", TimeInRange: new(72.5), Low: 1}, {Date: "2026-01-31", High: 2}},
	}
	for hour := range int64(24) {
		report.Hours = append(report.Hours, &sitemodels.InterventionHour{Hour: hour})
	}
	report.Hours[7].Low = 3
	hours := hoursChart(t.Context(), report).RenderSnippet().Option
	require.Contains(t, hours, `"color":"`+glucoseLow+`"`)
	require.Contains(t, hours, `"color":"`+glucoseHigh+`"`)
	require.Contains(t, hours, `"value":3`)
	days := daysChart(t.Context(), report, true).RenderSnippet()
	require.Contains(t, days.Option, `"color":"`+glucoseInRange+`"`)
	require.Contains(t, days.Option, `"value":72.5`)
	require.Contains(t, days.Option, `"value":"-"`)
	require.Contains(t, days.Option, `"max":100`)
	require.True(t, strings.Contains(days.Script, "'/reports/interventions/day-2026-01-30','/reports/interventions/day-2026-01-31'"))
	// Printed, a day opens nothing
	require.NotContains(t, daysChart(t.Context(), report, false).RenderSnippet().Script, "/reports/interventions/day-")
}
