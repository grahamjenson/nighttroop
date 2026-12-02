package sugarql

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A rule is not asked at every millisecond of history: it is asked at the times its answer can change. So the times
// a rule's answer was the same for, found that way, must be its answer at every second between, asked one by one.
// The values are at odd seconds, as real ones are.
func TestAnAnswerChangesOnlyAtItsMarks(t *testing.T) {
	rules := []string{
		"carbs",
		"glucose_reading",
		"glucose",
		"glucose < 100",
		"no glucose",
		"iob > 1",
		"hour >= 12",
		"carbs in last 7m",
		"carbs in next 7m",
		"insulin within 13m",
		"no insulin within 13m",
		"no glucose_reading for 11m",
		"glucose < 100 for 12m",
		"glucose > 90 in last 20m",
		"(glucose < 100 for 6m) in last 30m",
		"(carbs in next 7m) for 3m",
		"delta(glucose[11m]) < 0",
		"max_over_time(glucose[17m]) > 110",
		"count_over_time(glucose_reading) > 3",
		"predict_linear(glucose[16m], 30m) < 80",
		"extrapolate(glucose[16m], 30m) < 80",
		"possibly(glucose < 100 for 12m)",
		"possibly(glucose < 100 for 12m) at last glucose_reading",
		"delta(glucose[11m]) < 0 at last glucose_reading",
		"glucose < 100 for 12m at last glucose_reading",
		"(carbs in last 20m) at last insulin",
		"(glucose < 100 at last glucose_reading) for 12m",
		"count_over_time(glucose_reading[10m] offset 5m) > 0",
		"(sum_over_time(carbs[20m] offset 7m) >= 15) in next 9m",
		"sum_over_time(carbs[45m]) >= 30",
		"glucose < 100 and iob > 1",
		"glucose < 100 or not iob > 1",
		"insulin then carbs within 20m",
		"insulin then carbs within 20m then glucose < 95 within 40m",
		"glucose < 95 then carbs within 25m",
		"glucose < 95 then carbs within 25m then insulin within 30m",
		"glucose < 95 then carbs within 50m until insulin",
		"insulin then glucose < 95 within 1h until carbs",
		"(insulin then carbs within 20m) in last 30m",
		"hour = 12 for 30m",
	}
	from, to := noon.Add(-90*time.Minute), noon.Add(90*time.Minute)
	data := func() *Series {
		s := New(from, to, time.UTC)
		// Readings about each 5 minutes, with one missed for 25 minutes
		for n, mgdl := range []float64{120, 112, 104, 97, 92, 96, 101, 108, 99, 93, 91, 94, 102, 111, 118, 109, 98, 96} {
			at := from.Add(time.Duration(n)*5*time.Minute + time.Duration(7+n*13%60)*time.Second)
			if n >= 9 {
				at = at.Add(25 * time.Minute)
			}
			s.Add(GlucoseReading, at, mgdl)
		}
		for _, minute := range []int{-70, -31, 2, 14, 55} {
			s.Add(Insulin, noon.Add(minutes(minute)+23*time.Second), 1.5)
		}
		for _, minute := range []int{-62, -20, 5, 30, 61} {
			s.Add(Carbs, noon.Add(minutes(minute)+41*time.Second), 15)
		}
		for _, minute := range []int{-80, -40, -33, 10, 50} {
			s.Set(IOB, noon.Add(minutes(minute)+3*time.Second), float64((minute+80)%3))
		}
		return s
	}
	for _, rule := range rules {
		t.Run(rule, func(t *testing.T) {
			s, query := data(), mustParse(t, rule)
			var periods []Period
			var answers []Truth
			s.runs([]Query{query}, []Vars{nil}, func(period Period, truth []Truth) {
				periods, answers = append(periods, period), append(answers, truth[0])
			})
			require.NotEmpty(t, periods)
			require.True(t, from.Equal(periods[0].From))
			require.True(t, to.Equal(periods[len(periods)-1].To))
			n := 0
			for at := from; !at.After(to); at = at.Add(time.Second) {
				// The last period has the end of the series
				for n+1 < len(periods) && !at.Before(periods[n].To) {
					n++
				}
				answer, err := s.Ask(query, at, nil)
				require.NoError(t, err)
				require.Equal(t, answers[n], answer.Truth, "at %s, in the period from %s", at.Format(time.TimeOnly), periods[n].From.Format(time.TimeOnly))
			}
		})
	}
}
