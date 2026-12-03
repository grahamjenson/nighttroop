package db_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/retention"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/utils/testutils"
)

// A loop's doses are made from a packaged day's insulin series: what of each 5 minutes the doses of the day's events,
// which a person gave, do not give. Nothing is made where that is not known.
func TestColdAutomaticDoses(t *testing.T) {
	_, _, site := testutils.NewControlDBWithSite(t)
	ctx, q := t.Context(), site.SiteDB.Queries()
	day := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	const minute, hour = int64(60_000), int64(3_600_000)
	// keep writes a day's insulin series, units by the minute of the day their 5 minutes start at, and its events
	keep := func(of time.Time, units map[int64]float64, events *retention.EventsDay) {
		values := retention.InsulinBolus.Empty()
		for at, value := range units {
			values[at/5] = value
		}
		date := of.Format(time.DateOnly)
		require.NoError(t, q.UpsertColdDay(ctx, sitedb.UpsertColdDayParams{Kind: retention.InsulinBolus.Name, Date: date, Body: retention.PackGrid(retention.InsulinBolus, values)}))
		if events != nil {
			body, err := retention.PackEvents(*events)
			require.NoError(t, err)
			require.NoError(t, q.UpsertColdDay(ctx, sitedb.UpsertColdDayParams{Kind: retention.EventsKind, Date: date, Body: body}))
		}
	}
	dose := func(of time.Time, at int64, more map[string]any) map[string]any {
		event := map[string]any{"k": "insulin_doses", "id": "person", "occurred_at": float64(of.UnixMilli() + at)}
		for name, value := range more {
			event[name] = value
		}
		return event
	}
	start := day.UnixMilli()
	// The day before: a person's 1 U at once and 2 U over the hour from 23:30, half of it in the day; and a loop's 0.5 U
	keep(day.AddDate(0, 0, -1), map[int64]float64{23 * 60: 0.5, 23*60 + 30: 1.167, 23*60 + 35: 0.167, 23*60 + 40: 0.167, 23*60 + 45: 0.167, 23*60 + 50: 0.167, 23*60 + 55: 0.167},
		&retention.EventsDay{Events: []map[string]any{dose(day.AddDate(0, 0, -1), 23*hour+30*minute, map[string]any{"dose": 1.0, "extended_dose": 2.0, "extended_duration_ms": float64(hour)})}})
	// The day: the rest of that extended dose, with a loop's 0.1 U at 00:15; a loop's 0.3 U at 01:00; a person's 4.5 U
	// with a loop's 0.2 U at 02:00; a person's 4.5 U alone at 03:00; a loop's 0.5 U at 04:00, when a person injected 10 U
	// of basal insulin, which is not in the series; and 0.001 U at 05:00, which is less than a dose
	keep(day, map[int64]float64{0: 0.167, 5: 0.167, 10: 0.167, 15: 0.267, 20: 0.167, 25: 0.167, 60: 0.3, 120: 4.7, 180: 4.5, 240: 0.5, 300: 0.001},
		&retention.EventsDay{Events: []map[string]any{dose(day, 2*hour+minute, map[string]any{"dose": 4.5}), dose(day, 3*hour, map[string]any{"dose": 4.5}),
			dose(day, 4*hour, map[string]any{"dose": 10.0, "is_basal_insulin": true})}})
	// The day after has events that are not all kept, and the one after that has none: what is a person's is not known
	keep(day.AddDate(0, 0, 1), map[int64]float64{60: 0.3}, &retention.EventsDay{Events: []map[string]any{}, Dropped: 1})
	keep(day.AddDate(0, 0, 2), map[int64]float64{60: 0.3}, nil)

	type made struct {
		at    int64
		units float64
	}
	doses := func(from, to int64, limit int, oldestFirst bool, keep func(int64) bool) []made {
		found, err := db.ColdAutomaticDoses(ctx, q, from, to, limit, oldestFirst, keep, sitemodels.InsulinWithin)
		require.NoError(t, err)
		list := []made{}
		for _, dose := range found {
			require.Equal(t, db.ColdReadingID(dose.OccurredAt), dose.ID)
			require.True(t, *dose.Automatic)
			list = append(list, made{dose.OccurredAt - start, dose.Dose})
		}
		return list
	}
	any := func(int64) bool { return true }
	newest := []made{{4 * hour, 0.5}, {2 * hour, 0.2}, {hour, 0.3}, {15 * minute, 0.1}, {-hour, 0.5}}
	oldest := []made{{-hour, 0.5}, {15 * minute, 0.1}, {hour, 0.3}, {2 * hour, 0.2}, {4 * hour, 0.5}}
	for name, test := range map[string]struct {
		from, to    int64
		limit       int
		oldestFirst bool
		keep        func(int64) bool
		want        []made
	}{
		"all, the newest first":       {0, start + 10*24*hour, 100, false, any, newest},
		"all, the oldest first":       {0, start + 10*24*hour, 100, true, any, oldest},
		"the newest two":              {0, start + 10*24*hour, 2, false, any, newest[:2]},
		"the oldest two":              {0, start + 10*24*hour, 2, true, any, oldest[:2]},
		"from a time up to another":   {start + hour, start + 4*hour, 100, false, any, newest[1:3]},
		"but those that are not kept": {0, start + 10*24*hour, 100, false, func(at int64) bool { return at != start+hour }, append(newest[:2:2], newest[3:]...)},
		"none before the first day":   {0, start - 24*hour, 100, false, any, []made{}},
		"none wanted":                 {0, start + 10*24*hour, 0, false, any, []made{}},
	} {
		require.Equal(t, test.want, doses(test.from, test.to, test.limit, test.oldestFirst, test.keep), name)
	}
}
