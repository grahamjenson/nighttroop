package sugarql

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// How a rule was answered: for the rule, and for each part in it, the answer, the minutes from noon it was asked at
// and looked at, and the minutes of the values it read
func TestHowARuleWasAnswered(t *testing.T) {
	// explained is a part: its rule, its kind, its answer, when it was asked, the time it looked at, the values it
	// read, and its parts
	type explained struct {
		rule         string
		kind         string
		truth        Truth
		at, from, to int
		used         []int
		parts        []explained
	}
	low := Vars{"low": 160}
	tests := []struct {
		fixture string
		minute  int
		rule    string
		vars    Vars
		want    explained
	}{
		// A state is its newest value in the 12 minutes it stands
		{"rising", 5, "glucose < $low", low, explained{"glucose < $low", "value", True, 5, -7, 5, []int{0}, nil}},
		{"rising", 13, "glucose < $low", low, explained{"glucose < $low", "value", Unknown, 13, 1, 13, nil, nil}},
		// An event is at its own time
		{"rising", 0, "carbs", nil, explained{"carbs", "value", True, 0, 0, 0, []int{0}, nil}},
		{"rising", 1, "carbs", nil, explained{"carbs", "value", False, 1, 1, 1, nil, nil}},
		// A function reads every value of its range, and last only the newest
		{"rising", 0, "delta(glucose[15m]) >= 15", nil, explained{"delta(glucose[15m]) >= 15", "function", True, 0, -15, 0, []int{-15, -10, -5, 0}, nil}},
		{"rising", 0, "last(glucose offset 5m) = 150", nil, explained{"last(glucose offset 5m) = 150", "function", True, 0, -360, -5, []int{-5}, nil}},
		// A window of an event reads the events in it; its rule is shown at the one that decided it
		{"rising", 20, "insulin in last 30m", nil, explained{"insulin in last 30m", "window", True, 20, -10, 20, []int{-10},
			[]explained{{"insulin", "value", True, -10, -10, -10, []int{-10}, nil}}}},
		{"rising", 0, "no glucose_reading >= 150 for 10m", nil, explained{"no glucose_reading >= 150 for 10m", "window", False, 0, -10, 0, []int{-5, 0},
			[]explained{{"glucose_reading >= 150", "value", True, -5, -5, -5, []int{-5}, nil}}}},
		// A window of a state: the time that decided it, here the first time glucose was not over 130
		{"rising", 0, "glucose > 130 for 30m", nil, explained{"glucose > 130 for 30m", "window", False, 0, -30, 0, []int{-30},
			[]explained{{"glucose > 130", "value", False, -30, -42, -30, []int{-30}, nil}}}},
		// At last: the rule is asked at the newest value of the metric
		{"rising", 30, "glucose = 155 at last glucose_reading", nil, explained{"glucose = 155 at last glucose_reading", "at last", True, 30, 0, 30, []int{0},
			[]explained{{"glucose = 155", "value", True, 0, -12, 0, []int{0}, nil}}}},
		// And, or and not: each part, at the same time
		{"rising", 0, "carbs and not insulin", nil, explained{"carbs and (not insulin)", "and", True, 0, 0, 0, []int{0}, []explained{
			{"carbs", "value", True, 0, 0, 0, []int{0}, nil},
			{"not insulin", "not", True, 0, 0, 0, nil, []explained{{"insulin", "value", False, 0, 0, 0, nil, nil}}}}}},
		// A sequence: each step at the time it was, and a step with no time found is not reached
		{"rising", -10, "insulin then carbs within 20m", nil, explained{"insulin then carbs within 20m", "sequence", True, -10, -10, 10, []int{-10, 0}, []explained{
			{"insulin", "value", True, -10, -10, -10, []int{-10}, nil}, {"carbs", "value", True, 0, 0, 0, []int{0}, nil}}}},
		{"rising", -10, "insulin then carbs within 5m", nil, explained{"insulin then carbs within 5m", "sequence", False, -10, -10, -5, []int{-10}, []explained{
			{"insulin", "value", True, -10, -10, -10, []int{-10}, nil}, {"carbs", "value", False, -10, -10, -10, nil, nil}}}},
	}
	var check func(t *testing.T, want explained, got *Part)
	check = func(t *testing.T, want explained, got *Part) {
		require.Equal(t, want.rule, got.Rule)
		require.Equal(t, want.kind, got.Kind, want.rule)
		require.Equal(t, want.truth, got.Truth, want.rule)
		require.Equal(t, noon.Add(minutes(want.at)), got.At, want.rule)
		// "no ... for" does not have the millisecond that starts its time
		require.Equal(t, noon.Add(minutes(want.from)), got.From.Truncate(time.Second), want.rule+" from")
		require.Equal(t, noon.Add(minutes(want.to)), got.To, want.rule+" to")
		var used []int
		for _, value := range got.Used {
			used = append(used, int(value.At.Sub(noon).Minutes()))
		}
		require.Equal(t, want.used, used, want.rule+" used")
		require.Len(t, got.Parts, len(want.parts), want.rule)
		for n, part := range want.parts {
			check(t, part, got.Parts[n])
		}
	}
	for _, tt := range tests {
		t.Run(tt.fixture+"/"+tt.rule, func(t *testing.T) {
			s := fixtures[tt.fixture]()
			got, err := s.Explain(mustParse(t, tt.rule), noon.Add(minutes(tt.minute)), tt.vars)
			require.NoError(t, err)
			check(t, tt.want, got)
			// The answer is the one Ask gives
			answer, err := s.Ask(mustParse(t, tt.rule), noon.Add(minutes(tt.minute)), tt.vars)
			require.NoError(t, err)
			require.Equal(t, answer.Truth, got.Truth)
		})
	}
	// A step that was not reached says so
	s := fixtures["rising"]()
	got, err := s.Explain(mustParse(t, "insulin then carbs within 5m"), noon.Add(minutes(-10)), nil)
	require.NoError(t, err)
	require.True(t, got.Parts[0].Reached)
	require.False(t, got.Parts[1].Reached)
	// A variable with no value is an error, as for Ask
	_, err = s.Explain(mustParse(t, "glucose < $low"), noon, nil)
	require.EqualError(t, err, "no value for $low")
	// Every value of a metric, the oldest first
	points := s.Points(Insulin)
	require.Len(t, points, 2)
	require.Equal(t, Value{Metric: Insulin, At: noon.Add(minutes(-10)), Value: 3}, points[0])
}
