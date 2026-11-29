package site_settings_templ

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/models/sitemodels"
)

// A cold day marked to be packaged again says so, in the list and opened, and not that it was packaged in 1970. A day
// of events that did not all fit says how many are not kept.
func TestColdDaySaysItIsStaleAndWhatItDropped(t *testing.T) {
	stale := &sitemodels.ColdDay{Kind: "glucose", Date: "2026-01-31", Shape: "series", Version: 1, StepSeconds: 300, Steps: 288, Values: 1, Stale: true}
	dropped := &sitemodels.ColdDay{Kind: "events", Date: "2026-01-31", Shape: "events", Version: 2, Steps: 120, Values: 120, Dropped: 480, PackagedAt: 1_800_000_000_000}
	render := func(day *sitemodels.ColdDay, opened bool) string {
		var buf bytes.Buffer
		component := coldDayRow(day)
		if opened {
			component = ColdDay(day)
		}
		require.NoError(t, component.Render(t.Context(), &buf))
		return buf.String()
	}
	for _, opened := range []bool{false, true} {
		html := render(stale, opened)
		require.Contains(t, html, "To be packaged again")
		require.NotContains(t, html, "1970")
		require.NotContains(t, html, "not kept")
		html = render(dropped, opened)
		require.Contains(t, html, "480")
		require.Contains(t, html, "not kept")
		require.NotContains(t, html, "To be packaged again")
	}
	require.Contains(t, render(stale, true), `id="site--cold-day--stale"`)
	require.Contains(t, render(dropped, true), `id="site--cold-day--dropped"`)
	require.Contains(t, render(dropped, false), `id="site--cold-day--events--2026-01-31--dropped"`)
}
