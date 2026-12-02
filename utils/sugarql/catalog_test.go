package sugarql

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func rule(t *testing.T, rules Rules, name string) Query {
	for _, r := range rules {
		if r.Name == name {
			return r.Query
		}
	}
	t.Fatalf("no rule %s", name)
	return nil
}

// The chain rules find the intervention that another followed, and say when each was
func TestChainRules(t *testing.T) {
	// minutes from noon of each intervention, by what it was against
	type steps = []int
	tests := []struct {
		name        string
		high, low   []int
		rule        string
		want        []steps
		firstAtNoon string
	}{
		{"carbs against a low 3 hours after a dose against a high", []int{0, 600}, []int{180}, "low_after_high", []steps{{0, 180}}, "low_after_high"},
		{"the same, asked for a high after a low: the next dose is 7 hours on", []int{0, 600}, []int{180}, "high_after_low", nil, "low_after_high"},
		{"a dose against a high 2 hours after carbs against a low", []int{120}, []int{0}, "high_after_low", []steps{{0, 120}}, "high_after_low"},
		{"two doses, then carbs: each dose has the carbs after it", []int{0, 60}, []int{120}, "low_after_high", []steps{{0, 120}, {60, 120}}, "low_after_high"},
		{"carbs 7 hours after a dose", []int{0}, []int{420}, "low_after_high", nil, ""},
		{"only doses", []int{0, 60}, nil, "low_after_high", nil, ""},
		{"none", nil, nil, "low_after_high", nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name+"/"+tt.rule, func(t *testing.T) {
			s := New(noon.Add(-time.Hour), noon.Add(12*time.Hour), time.UTC)
			for _, minute := range tt.high {
				s.Add(Intervention, noon.Add(minutes(minute)), 1, "against", "high")
			}
			for _, minute := range tt.low {
				s.Add(Intervention, noon.Add(minutes(minute)), 1, "against", "low")
			}
			var want []Match
			for _, steps := range tt.want {
				match := Match{At: at(s, steps[0])}
				for _, minute := range steps {
					match.Steps = append(match.Steps, at(s, minute))
				}
				want = append(want, match)
			}
			require.Equal(t, want, matchesOf(t, s, rule(t, ChainRules, tt.rule), nil))
			require.Equal(t, tt.firstAtNoon, first(t, ChainRules, s, noon, nil))
		})
	}
}
