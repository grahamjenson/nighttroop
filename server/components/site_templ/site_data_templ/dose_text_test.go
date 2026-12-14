package site_data_templ

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/models/sitemodels"
)

// A dose in the summary's insulin and carbs table and on the Insulin Doses page shows its extended dose and the time it is given over, after the dose given at
// once unless that is 0, and an extended dose with no time is given at once
func TestDoseText(t *testing.T) {
	tests := []struct {
		name string
		dose *sitemodels.SiteInsulinDose
		text string
	}{
		{"a bolus", &sitemodels.SiteInsulinDose{Dose: 2.5}, "2.5 U"},
		{"a combo bolus", &sitemodels.SiteInsulinDose{Dose: 1.2, ExtendedDose: new(1.8), ExtendedDurationMinutes: new(int64(120))}, "1.2 U + 1.8 U over 2 h"},
		{"an extended bolus", &sitemodels.SiteInsulinDose{Dose: 0, ExtendedDose: new(2.0), ExtendedDurationMinutes: new(int64(90))}, "2 U over 1 h 30 min"},
		{"an extended dose with no time", &sitemodels.SiteInsulinDose{Dose: 1, ExtendedDose: new(2.0)}, "3 U"},
		{"an extended dose of 0", &sitemodels.SiteInsulinDose{Dose: 1, ExtendedDose: new(0.0), ExtendedDurationMinutes: new(int64(120))}, "1 U"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.text, DoseText(context.Background(), tt.dose, " U"))
		})
	}
	// On the graph its unit follows the number, as in 2.5U, and under a heading that names the unit it has none
	combo := &sitemodels.SiteInsulinDose{Dose: 0.3, ExtendedDose: new(0.7), ExtendedDurationMinutes: new(int64(60))}
	require.Equal(t, "0.3U + 0.7U over 1 h", DoseText(context.Background(), combo, "U"))
	require.Equal(t, "0.3 + 0.7 over 1 h", DoseText(context.Background(), combo, ""))
}

// The Insulin Doses page says a dose in its row and as the title of its details as the summary does: an extended bolus
// is not "0", and a dose of 1 is not "1 units"
func TestInsulinDosesPageShowsTheExtendedDose(t *testing.T) {
	tests := []struct {
		name       string
		dose       *sitemodels.SiteInsulinDose
		row, title string
	}{
		{"a dose of 1", &sitemodels.SiteInsulinDose{ID: "r1", Dose: 1}, ">1</td>", ">1 U</h2>"},
		{"a combo bolus", &sitemodels.SiteInsulinDose{ID: "r1", Dose: 4, ExtendedDose: new(2.0), ExtendedDurationMinutes: new(int64(120))}, ">4 + 2 over 2 h</td>", ">4 U + 2 U over 2 h</h2>"},
		{"an extended bolus", &sitemodels.SiteInsulinDose{ID: "r1", Dose: 0, ExtendedDose: new(2.0), ExtendedDurationMinutes: new(int64(90))}, ">2 over 1 h 30 min</td>", ">2 U over 1 h 30 min</h2>"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var row, modal bytes.Buffer
			require.NoError(t, InsulinDoseCreated(tt.dose).Render(context.Background(), &row))
			require.Contains(t, row.String(), tt.row)
			require.NoError(t, InsulinDoseModal(tt.dose).Render(context.Background(), &modal))
			require.Contains(t, modal.String(), tt.title)
		})
	}
}
