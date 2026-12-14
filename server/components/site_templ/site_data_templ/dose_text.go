package site_data_templ

import (
	"context"

	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/utils/display"
	"nighttroop.t1d.nz/utils/i18n"
)

// DoseText is a dose's units, with a combo or extended bolus's extended units and the time they are given over, as
// "1.2 U + 1.8 U over 2 h", or "2 U over 2 h" when none is given at once, each followed by unit, as " U" in a table,
// "U" on the graph, or none under a heading that names the unit. An extended dose with no time is given at once, as
// the daily dose counts it.
func DoseText(ctx context.Context, d *sitemodels.SiteInsulinDose, unit string) string {
	if d.IsBasalInsulin != nil && *d.IsBasalInsulin {
		// Basal insulin, as long acting insulin injected, says so, as it counts as basal, not as a bolus
		return i18n.T(ctx, "site.summary.intake.basal_insulin", i18n.Data{"Dose": doseAmount(ctx, d, unit)})
	}
	return doseAmount(ctx, d, unit)
}

// doseAmount is a dose's units, with its extended dose and how long that is given over
func doseAmount(ctx context.Context, d *sitemodels.SiteInsulinDose, unit string) string {
	dose := display.Value(ctx, &d.Dose, unit)
	if d.ExtendedDose == nil || *d.ExtendedDose <= 0 {
		return dose
	}
	if d.ExtendedDurationMinutes == nil || *d.ExtendedDurationMinutes <= 0 {
		return display.Value(ctx, new(d.Dose+*d.ExtendedDose), unit)
	}
	data := i18n.Data{"Dose": dose, "Extended": display.Value(ctx, d.ExtendedDose, unit),
		"Duration": display.Duration(ctx, *d.ExtendedDurationMinutes*60_000)}
	if d.Dose == 0 {
		return i18n.T(ctx, "site.summary.intake.extended_only", data)
	}
	return i18n.T(ctx, "site.summary.intake.extended", data)
}
