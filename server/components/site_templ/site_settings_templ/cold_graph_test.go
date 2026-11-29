package site_settings_templ

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/models/sitemodels"
)

// A day's graph draws each value at its step of the day, the greatest at the top and the least at the bottom with
// all of its mark inside the graph; a day of one value, or of the same value, is drawn in the middle
func TestColdGraphDrawsEachValueAtItsStep(t *testing.T) {
	start := time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC).UnixMilli()
	day := &sitemodels.ColdDay{Date: "2026-01-31", StepSeconds: 300, Steps: 288, Min: new(70.0), Max: new(170.0)}
	at := func(step int64) sitemodels.ColdPoint { return sitemodels.ColdPoint{At: start + step*300_000} }
	require.Equal(t, "0", coldGraphX(day, at(0)))
	require.Equal(t, "144", coldGraphX(day, at(144)))
	require.Equal(t, "287", coldGraphX(day, at(287)))
	require.Equal(t, "0.0", coldGraphY(day, 170))
	require.Equal(t, "97.0", coldGraphY(day, 70))
	require.Equal(t, "48.5", coldGraphY(day, 120))
	flat := &sitemodels.ColdDay{Date: "2026-01-31", StepSeconds: 3600, Steps: 24, Min: new(80.0), Max: new(80.0)}
	require.Equal(t, "48.5", coldGraphY(flat, 80))
	require.Equal(t, "5", coldGraphX(flat, sitemodels.ColdPoint{At: start + 5*3_600_000}))
}
