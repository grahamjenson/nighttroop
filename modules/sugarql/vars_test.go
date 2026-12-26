package sugarql

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A variable a rule names must have a value of its type: asking without one, or with one outside its type, is an
// error that names it, whichever way the rule is asked, and no value is assumed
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
		{"Now of a series of no time", func(_ *Series, vars Vars) error {
			_, err := New(noon, noon.Add(-time.Hour), time.UTC).Now(low, vars)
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
	glucose0, minutes := "$low of 0 is outside glucose: 20 to 1000 mg/dL", "$minutes of -5 is outside minutes: 0 to 44640 min; $range of 1.5 is not a whole number, as minutes is"
	values := []struct {
		name    string
		vars    Vars
		missing map[bool]string // by whether the way asks the rules, "" for no error
	}{
		{"every variable", all, map[bool]string{false: "", true: ""}},
		{"more than the rule names", Vars{"low": 20, "minutes": 0, "drop": 0, "range": 0, "high": 1000, "other": -1}, map[bool]string{false: "", true: ""}},
		{"0 minutes is a value", Vars{"low": 70, "minutes": 0, "drop": 0, "range": 0, "high": 180}, map[bool]string{false: "", true: ""}},
		{"some", some, map[bool]string{false: "no value for $drop, $range", true: "no value for $high"}},
		{"none", nil, map[bool]string{false: "no value for $drop, $low, $minutes, $range", true: "no value for $high, $low"}},
		// A value that is not one of its variable's type: a glucose of 0, minutes less than none, part of a minute
		{"a glucose of 0", Vars{"low": 0, "minutes": 10, "drop": 15, "range": 15, "high": 180}, map[bool]string{false: glucose0, true: glucose0}},
		{"minutes that are not", Vars{"low": 70, "minutes": -5, "drop": 15, "range": 1.5, "high": 180}, map[bool]string{false: minutes, true: ""}},
		{"a drop over the most", Vars{"low": 70, "minutes": 10, "drop": 501, "range": 15, "high": 180},
			map[bool]string{false: "$drop of 501 is outside glucose_change: 0 to 500 mg/dL", true: ""}},
		{"none and not one", Vars{"low": 1001, "minutes": 10}, map[bool]string{
			false: "no value for $drop, $range; $low of 1001 is outside glucose: 20 to 1000 mg/dL",
			true:  "no value for $high; $low of 1001 is outside glucose: 20 to 1000 mg/dL"}},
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
				var wrong *VarsError
				require.ErrorAs(t, err, &wrong)
				require.NotEmpty(t, append(wrong.Missing, wrong.Invalid...))
			})
		}
	}
}

// A variable can be the value of a label, as the device an alarm is of: it is text, and the rule asks of the metrics
// with that label
func TestAVariableThatIsALabelsValue(t *testing.T) {
	rule := mustParse(t, "battery{device=$device} < $percent and not charging{device=$device} = 1")
	tests := []struct {
		name string
		vars Vars
		want Truth
		err  string
	}{
		{"the phone, which is low and charges", Vars{"device": "phone", "percent": 20}, False, ""},
		{"the pump, which is not low", Vars{"device": "pump", "percent": 20}, False, ""},
		{"the pump, with a percent it is under", Vars{"device": "pump", "percent": 90}, True, ""},
		{"a device with no statuses", Vars{"device": "watch", "percent": 20}, Unknown, ""},
		{"no device", Vars{"percent": 20}, Unknown, "no value for $device"},
		{"a device that is a number", Vars{"device": 7, "percent": 20}, Unknown, "$device of 7 is not text, as the value of a label is"},
		{"a percent that is text", Vars{"device": "phone", "percent": "low"}, Unknown, `$percent of "low" is not a number, as percent is`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			answer, err := fixtures["devices"]().Ask(rule, noon, tt.vars)
			if tt.err != "" {
				require.EqualError(t, err, tt.err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, answer.Truth)
		})
	}
	require.Equal(t, "battery{device=$device} < $percent and (not charging{device=$device} = 1)", rule.String())
}
