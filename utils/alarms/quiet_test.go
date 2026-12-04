package alarms

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/utils/sugarql"
)

// The parts of an alarm's periods it was quiet for are those its louder alarm, turned on, was active for too
func TestQuietPeriods(t *testing.T) {
	type span struct{ from, to int64 } // minutes
	periods := func(spans ...span) []sugarql.Period {
		var all []sugarql.Period
		for _, s := range spans {
			all = append(all, sugarql.Period{From: time.UnixMilli(s.from * minute), To: time.UnixMilli(s.to * minute)})
		}
		return all
	}
	low, urgentLow := LowAlarm{}, UrgentLowAlarm{}
	tests := []struct {
		name   string
		alarm  Alarm
		active map[Type][]sugarql.Period
		want   [][]span
	}{
		{"an alarm that is off has no period", low, map[Type][]sugarql.Period{UrgentLow: periods(span{0, 10})}, [][]span{}},
		{"its louder alarm is off", low, map[Type][]sugarql.Period{Low: periods(span{0, 10})}, [][]span{nil}},
		{"its louder alarm was never active", low, map[Type][]sugarql.Period{Low: periods(span{0, 10}), UrgentLow: nil}, [][]span{nil}},
		{"an alarm no other quiets", urgentLow, map[Type][]sugarql.Period{UrgentLow: periods(span{0, 10}), Low: periods(span{0, 10})}, [][]span{nil}},
		{"another alarm does not quiet it", low, map[Type][]sugarql.Period{Low: periods(span{0, 10}), UrgentHigh: periods(span{0, 10}), High: periods(span{0, 10})}, [][]span{nil}},
		{"the louder alarm inside its period", low, map[Type][]sugarql.Period{Low: periods(span{0, 30}), UrgentLow: periods(span{10, 20})}, [][]span{{{10, 20}}}},
		{"the louder alarm for all of it", low, map[Type][]sugarql.Period{Low: periods(span{10, 20}), UrgentLow: periods(span{0, 30})}, [][]span{{{10, 20}}}},
		{"the louder alarm over its start and its end", low, map[Type][]sugarql.Period{Low: periods(span{10, 30}), UrgentLow: periods(span{0, 15}, span{25, 40})}, [][]span{{{10, 15}, {25, 30}}}},
		{"the louder alarm only touches it", low, map[Type][]sugarql.Period{Low: periods(span{10, 20}), UrgentLow: periods(span{0, 10}, span{20, 30})}, [][]span{nil}},
		{"each period has its own parts", low, map[Type][]sugarql.Period{Low: periods(span{0, 10}, span{20, 30}, span{40, 50}), UrgentLow: periods(span{5, 25}, span{26, 27}, span{60, 70})},
			[][]span{{{5, 10}}, {{20, 25}, {26, 27}}, nil}},
		{"the low quiets the predicted low", PredictedLowAlarm{}, map[Type][]sugarql.Period{PredictedLow: periods(span{0, 10}), Low: periods(span{5, 20}), UrgentLow: periods(span{0, 20})}, [][]span{{{5, 10}}}},
		{"the urgent high quiets the high", HighAlarm{}, map[Type][]sugarql.Period{High: periods(span{0, 10}), UrgentHigh: periods(span{2, 4})}, [][]span{{{2, 4}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := [][]span{}
			for _, parts := range QuietPeriods(tt.alarm, tt.active) {
				var spans []span
				for _, part := range parts {
					spans = append(spans, span{part.From.UnixMilli() / minute, part.To.UnixMilli() / minute})
				}
				got = append(got, spans)
			}
			require.Equal(t, tt.want, got)
		})
	}
}

// Over a history, an alarm is in a quiet part exactly when a check then finds it active and, with no snooze, not
// alerting
func TestQuietPeriodsAreWhenACheckFindsItQuiet(t *testing.T) {
	start := int64(1_000 * minute)
	var readings []Reading
	for i, mgdl := range []float64{100, 68, 67, 50, 49, 66, 65, 48, 90, 100, 190, 280, 281, 200, 199, 198, 197, 290, 150, 60, 100} {
		readings = append(readings, Reading{At: start + int64(i)*5*minute, Mgdl: mgdl})
	}
	end := readings[len(readings)-1].At
	for _, on := range [][]Alarm{
		{UrgentLowAlarm{Mgdl: 56}, LowAlarm{Mgdl: 72, Minutes: 5}, PredictedLowAlarm{Mgdl: 72, Minutes: 20}, UrgentHighAlarm{Mgdl: 270}, HighAlarm{Mgdl: 180, Minutes: 10}},
		// With the urgent ones off, the low and the high are not quiet
		{LowAlarm{Mgdl: 72, Minutes: 5}, PredictedLowAlarm{Mgdl: 72, Minutes: 20}, HighAlarm{Mgdl: 180, Minutes: 10}},
	} {
		s, active, quietParts := seriesOf(end, readings), map[Type][]sugarql.Period{}, 0
		for _, alarm := range on {
			periods, err := s.Periods(alarm.Rule(), alarm.Vars())
			require.NoError(t, err)
			active[alarm.Type()] = periods
		}
		for _, alarm := range on {
			var quiet []sugarql.Period
			for _, parts := range QuietPeriods(alarm, active) {
				quiet = append(quiet, parts...)
			}
			quietParts += len(quiet)
			for at := start; at < end; at += minute {
				var until []Reading
				for _, reading := range readings {
					if reading.At <= at {
						until = append(until, reading)
					}
				}
				result, err := check(on, Machines{}, seriesOf(at, until), at)
				require.NoError(t, err)
				checked := slices.Contains(result.Active, alarm.Type()) && !slices.Contains(result.Alerting, alarm.Type())
				in := slices.ContainsFunc(quiet, func(p sugarql.Period) bool {
					return !time.UnixMilli(at).Before(p.From) && time.UnixMilli(at).Before(p.To)
				})
				require.Equal(t, checked, in, "%s at %d minutes", alarm.Type(), (at-start)/minute)
			}
		}
		// The first has quiet parts of the low, the predicted low and the high; the second only of the predicted low
		require.Positive(t, quietParts)
	}
}
