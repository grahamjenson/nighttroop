package sugarql

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

var noon = time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)

func minutes(n int) time.Duration { return time.Duration(n) * time.Minute }

// series is 6 hours of buckets before a time and 1 after, timed by it
func series(at time.Time) *Series {
	return New(at.Add(-6*time.Hour), at.Add(time.Hour), at, time.UTC)
}

// point is a value of a metric, minutes from noon: an event that is added, or a state that is set, with labels in
// pairs of a name and its value
type point struct {
	metric string
	minute int
	value  float64
	labels []string
}

// fill gives a series points: a state the catalog has as of an event is added as the event, another state is set,
// and any other metric is added
func fill(s *Series, points ...point) *Series {
	for _, p := range points {
		at, def := noon.Add(minutes(p.minute)), Catalog[p.metric]
		switch {
		case def.Of != "":
			s.Add(def.Of, at, p.value, p.labels...)
		case def.Kind == State:
			s.Set(p.metric, at, p.value, p.labels...)
		default:
			s.Add(p.metric, at, p.value, p.labels...)
		}
	}
	return s
}

// readings are glucose readings each 5 minutes, the last at a minute from noon
func readings(last int, mgdl ...float64) []point {
	var points []point
	for i, value := range mgdl {
		points = append(points, point{metric: Glucose, minute: last - 5*(len(mgdl)-1-i), value: value})
	}
	return points
}

// The data the matrices ask rules of, each by its name
var fixtures = map[string]func() *Series{
	// No data at all
	"empty": func() *Series { return series(noon) },
	// Carbs at noon and nothing else: no reading, no loop's report, no dose
	"carbs only": func() *Series { return fill(series(noon), point{Carbs, 0, 15, nil}) },
	// Readings each 5 minutes for an hour, rising from 100 to 155 at noon and then none; 12 g and 8 g of carbs in the
	// minute of noon; 3 U 10 minutes before and 1 U 40 minutes after
	"rising": func() *Series {
		return fill(series(noon), append(readings(0, 100, 105, 110, 115, 120, 125, 130, 135, 140, 145, 150, 155),
			point{Carbs, 0, 12, nil}, point{Carbs, 0, 8, nil}, point{Insulin, -10, 3, nil}, point{Insulin, 40, 1, nil})...)
	},
	// A phone at 15% that charges and a pump at 80% that does not, and a reading
	"devices": func() *Series {
		return fill(series(noon), point{Battery, 0, 15, []string{"device", "phone"}}, point{Charging, 0, 1, []string{"device", "phone"}},
			point{Battery, 0, 80, []string{"device", "pump"}}, point{Charging, 0, 0, []string{"device", "pump"}}, point{Glucose, 0, 100, nil})
	},
	// A basal of 0.8 U/hr from 2 hours before noon, a temp basal of 1.5 U/hr set 30 minutes before, and 0.8 again at
	// noon; a loop's report of 2 U on board 10 minutes before; a phone at 15% 40 minutes before
	"pump": func() *Series {
		return fill(series(noon), point{Basal, -120, 0.8, nil}, point{TempBasal, -30, 1.5, nil}, point{Basal, -30, 1.5, nil},
			point{Basal, 0, 0.8, nil}, point{IOB, -10, 2, nil}, point{Battery, -40, 15, []string{"device", "phone"}})
	},
	// 10 hours: a dose against a high at noon and 3 hours after; carbs against a low 100 and 110 minutes after noon;
	// glucose 62 at 90 minutes and 65 at 7 hours
	"day": func() *Series {
		return fill(New(noon.Add(-time.Hour), noon.Add(9*time.Hour), noon, time.UTC),
			point{Insulin, 0, 2, []string{"reason", "high"}}, point{Insulin, 180, 1, []string{"reason", "high"}},
			point{Carbs, 100, 15, []string{"reason", "low"}}, point{Carbs, 110, 10, []string{"reason", "low"}},
			point{Glucose, 90, 62, nil}, point{Glucose, 420, 65, nil})
	},
	// 5 hours: readings each 5 minutes for 2 hours from noon, 100, then 72 from 40 minutes, 60 from 60 and 76 from
	// 80, and none after; 15 g of carbs at 50, 65 and 100 minutes
	"low run": func() *Series {
		var points []point
		for minute := 0; minute <= 120; minute += 5 {
			mgdl := 100.0
			switch {
			case minute >= 80:
				mgdl = 76
			case minute >= 60:
				mgdl = 60
			case minute >= 40:
				mgdl = 72
			}
			points = append(points, point{Glucose, minute, mgdl, nil})
		}
		points = append(points, point{Carbs, 50, 15, nil}, point{Carbs, 65, 15, nil}, point{Carbs, 100, 15, nil})
		return fill(New(noon.Add(-time.Hour), noon.Add(4*time.Hour), noon, time.UTC), points...)
	},
}

// at is when the bucket of a minute from noon starts
func at(s *Series, minute int) time.Time { return s.Time(s.Index(noon.Add(minutes(minute)))) }

func mustParse(t testing.TB, rule string) Query {
	query, err := Parse(rule)
	require.NoError(t, err, rule)
	return query
}

// The ways to ask a rule, for a test that gives every variable a value and loads without error

func isAt(t testing.TB, s *Series, q Query, at time.Time, vars Vars) bool {
	is, err := s.At(q, at, vars)
	require.NoError(t, err)
	return is
}

func isNow(t testing.TB, s *Series, q Query, vars Vars) bool {
	is, err := s.Now(q, vars)
	require.NoError(t, err)
	return is
}

func matchesOf(t testing.TB, s *Series, q Query, vars Vars) []Match {
	matches, err := s.Matches(q, vars)
	require.NoError(t, err)
	return matches
}

func first(t testing.TB, rules Rules, s *Series, at time.Time, vars Vars) string {
	name, err := rules.First(s, at, vars)
	require.NoError(t, err)
	return name
}
