package buckets

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A variable a rule names must have a value: asking without one is an error that names it, whichever way the rule
// is asked, and no value is assumed
func TestAVariableWithNoValueIsAnError(t *testing.T) {
	low := mustParse(t, "glucose < $low for $minutes and delta(glucose[$range]) <= -$drop")
	rules := MustRules("reading", "glucose", "low", "glucose < $low", "high", "glucose > $high")
	some, all := Vars{"low": 70, "minutes": 10}, Vars{"low": 70, "minutes": 10, "drop": 15, "range": 15, "high": 180}
	ways := []struct {
		name string
		ask  func(s *Series, vars Vars) error
	}{
		{"Ask", func(s *Series, vars Vars) error { _, err := s.Ask(low, noon, vars); return err }},
		{"At", func(s *Series, vars Vars) error { _, err := s.At(low, noon, vars); return err }},
		{"Now", func(s *Series, vars Vars) error { _, err := s.Now(low, vars); return err }},
		{"Now of no buckets", func(_ *Series, vars Vars) error {
			_, err := New(noon, noon.Add(-time.Hour), noon, time.UTC).Now(low, vars)
			return err
		}},
		{"Where", func(s *Series, vars Vars) error { _, err := s.Where(low, vars); return err }},
		{"Matches", func(s *Series, vars Vars) error { _, err := s.Matches(low, vars); return err }},
		{"Periods", func(s *Series, vars Vars) error { _, err := s.Periods(low, vars); return err }},
		{"Reach", func(_ *Series, vars Vars) error { _, _, err := Reach(low, vars); return err }},
		{"Compare, before", func(s *Series, vars Vars) error { _, err := s.Compare(low, vars, low, all); return err }},
		{"Compare, after", func(s *Series, vars Vars) error { _, err := s.Compare(low, all, low, vars); return err }},
		// Rules: every rule's variables, whichever is the first that is true
		{"Rules.First", func(s *Series, vars Vars) error { _, err := rules.First(s, noon, vars); return err }},
		{"Rules.Compare, before", func(s *Series, vars Vars) error {
			_, err := rules.Compare(s, []time.Time{noon}, vars, rules, all)
			return err
		}},
		{"Rules.Compare, after", func(s *Series, vars Vars) error {
			_, err := rules.Compare(s, []time.Time{noon}, all, rules, vars)
			return err
		}},
	}
	values := []struct {
		name    string
		vars    Vars
		missing map[bool]string // by whether the way asks the rules, "" for no error
	}{
		{"every variable", all, map[bool]string{false: "", true: ""}},
		{"more than the rule names", Vars{"low": 0, "minutes": 0, "drop": 0, "range": 0, "high": 0, "other": 1}, map[bool]string{false: "", true: ""}},
		{"some", some, map[bool]string{false: "no value for $drop, $range", true: "no value for $high"}},
		{"none", nil, map[bool]string{false: "no value for $drop, $low, $minutes, $range", true: "no value for $high, $low"}},
		{"a value of 0 is a value", Vars{"low": 0, "minutes": 0, "drop": 0, "range": 0, "high": 0}, map[bool]string{false: "", true: ""}},
	}
	for _, way := range ways {
		for _, value := range values {
			t.Run(way.name+"/"+value.name, func(t *testing.T) {
				err := way.ask(fixtures["rising"](), value.vars)
				want := value.missing[strings.HasPrefix(way.name, "Rules")]
				if want == "" {
					require.NoError(t, err)
					return
				}
				require.EqualError(t, err, want)
				var missing *VarsError
				require.ErrorAs(t, err, &missing)
				require.NotEmpty(t, missing.Missing)
			})
		}
	}
}
