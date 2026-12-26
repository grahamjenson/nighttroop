package reasons

import (
	"testing"
	"time"

	"github.com/grahamjenson/nighttroop/modules/sugarql"
	"github.com/stretchr/testify/require"
)

var noon = time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)

// Each chain rule is true at an intervention that another, against what the rule names last, was 6 hours or less
// before, and at no other time
func TestChainRules(t *testing.T) {
	// minutes from noon of each intervention, by what it was against, and of the times each rule is true at
	tests := []struct {
		name      string
		high, low []int
		want      map[string][]int
	}{
		{"carbs against a low 3 hours after a dose against a high: the next dose is 7 hours on", []int{0, 600}, []int{180}, map[string][]int{"low_after_high": {180}}},
		{"a dose against a high 2 hours after carbs against a low", []int{120}, []int{0}, map[string][]int{"high_after_low": {120}}},
		{"two doses, then carbs", []int{0, 60}, []int{120}, map[string][]int{"low_after_high": {120}, "high_after_high": {60}}},
		{"carbs, then carbs 6 hours after, to the minute", nil, []int{0, 360}, map[string][]int{"low_after_low": {360}}},
		{"carbs 7 hours after a dose, and carbs 7 hours after those", []int{0}, []int{420, 840}, map[string][]int{}},
		{"a dose and carbs at the same time: each is after the other", []int{0}, []int{0}, map[string][]int{"low_after_high": {0}, "high_after_low": {0}}},
		{"one dose", []int{0}, nil, map[string][]int{}},
		{"none", nil, nil, map[string][]int{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := sugarql.New(noon.Add(-time.Hour), noon.Add(16*time.Hour), time.UTC)
			for _, minute := range tt.high {
				s.Add(sugarql.Intervention, noon.Add(time.Duration(minute)*time.Minute), 1, "against", "high")
			}
			for _, minute := range tt.low {
				s.Add(sugarql.Intervention, noon.Add(time.Duration(minute)*time.Minute), 1, "against", "low")
			}
			got := map[string][]int{}
			for _, rule := range ChainRules {
				times, err := s.Where(rule.Query, nil)
				require.NoError(t, err)
				for _, at := range times {
					got[rule.Name] = append(got[rule.Name], int(at.Sub(noon)/time.Minute))
				}
			}
			require.Equal(t, tt.want, got)
		})
	}
	// Two against the same in one millisecond are one event of 2: each is after the other
	s := sugarql.New(noon.Add(-time.Hour), noon.Add(time.Hour), time.UTC)
	s.Add(sugarql.Intervention, noon, 1, "against", "low")
	s.Add(sugarql.Intervention, noon, 1, "against", "low")
	for _, rule := range ChainRules {
		is, err := s.At(rule.Query, noon, nil)
		require.NoError(t, err)
		require.Equal(t, rule.Name == "low_after_low", is, rule.Name)
	}
}

// The text of each chain rule parses to the rule
func TestChainRulesParse(t *testing.T) {
	for _, rule := range ChainRules {
		again, err := sugarql.Parse(rule.Query.String())
		require.NoError(t, err, rule.Query.String())
		require.Equal(t, rule.Query, again, rule.Query.String())
	}
}
