package site_settings_templ

import (
	"bytes"
	"regexp"
	"strings"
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
			component = ColdDay(day, []string{day.Kind})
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

// An opened day's buttons are the same, in the same order, on every day, so they do not move as a person goes through
// the days: each kind the site has, those the day has not disabled, and a step to a day that is not there disabled at
// the same width as one that is
func TestColdDayNavIsTheSameOnEveryDay(t *testing.T) {
	siteKinds := []string{"carbs", "events", "glucose", "iob"}
	before, after := "2026-01-30", "2026-02-01"
	full := &sitemodels.ColdDay{Kind: "events", Date: "2026-01-31", Shape: "events", Version: 2, Previous: &before, Next: &after, Kinds: siteKinds}
	sparse := &sitemodels.ColdDay{Kind: "events", Date: "2026-02-01", Shape: "events", Version: 2, Previous: &before, Kinds: []string{"events"}}
	buttons := regexp.MustCompile(`<(a|button)[^>]*id="site--cold-day--(previous|next|kind--[a-z_]+|report)"[^>]*>`)
	ids := func(day *sitemodels.ColdDay) ([]string, string) {
		var buf bytes.Buffer
		require.NoError(t, ColdDay(day, siteKinds).Render(t.Context(), &buf))
		var found []string
		for _, match := range buttons.FindAllStringSubmatch(buf.String(), -1) {
			found = append(found, match[2])
			if strings.HasPrefix(match[2], "previous") || strings.HasPrefix(match[2], "next") {
				require.Contains(t, match[0], "w-36", match[2])
			}
		}
		return found, buf.String()
	}
	fullIDs, _ := ids(full)
	sparseIDs, html := ids(sparse)
	require.Equal(t, []string{"previous", "next", "kind--carbs", "kind--events", "kind--glucose", "kind--iob", "report"}, fullIDs)
	require.Equal(t, fullIDs, sparseIDs)
	for _, kind := range []string{"carbs", "glucose", "iob"} {
		require.Regexp(t, `<button[^>]*id="site--cold-day--kind--`+kind+`"[^>]*disabled`, html, kind)
	}
	require.Regexp(t, `<a[^>]*id="site--cold-day--kind--events"[^>]*aria-current="page"`, html)
	require.Regexp(t, `<button[^>]*id="site--cold-day--next"[^>]*disabled`, html)
}
