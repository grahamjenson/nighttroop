package sugarql

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// span is a time from a time after noon to another, which it does not have
type span struct{ from, to time.Duration }

// ms is the first time after a time: a rule that is true at a time stops a millisecond after it
const ms = time.Millisecond

// When a rule was true in the history a series holds, each time as long as it stayed true
func TestWhenARuleWasTrue(t *testing.T) {
	tests := []struct {
		fixture, rule string
		vars          Vars
		want          []span
	}{
		// Under 70 from 60 minutes, so for 10 minutes from 70, until the reading of 76 at 80
		{"low run", "glucose < $low for 10m", Vars{"low": 70}, []span{{70 * time.Minute, 80 * time.Minute}}},
		// A low of 75 would have been active 20 minutes sooner
		{"low run", "glucose < $low for 10m", Vars{"low": 75}, []span{{50 * time.Minute, 80 * time.Minute}}},
		// A low of 80 also from 80 to the last reading, at 120, and the 12 minutes it is held
		{"low run", "glucose < $low for 10m", Vars{"low": 80}, []span{{50 * time.Minute, 132*time.Minute + ms}}},
		{"low run", "glucose < $low for 20m", Vars{"low": 70}, nil},
		{"low run", "carbs", nil, []span{{50 * time.Minute, 50*time.Minute + ms}, {65 * time.Minute, 65*time.Minute + ms}, {100 * time.Minute, 100*time.Minute + ms}}},
		{"low run", "carbs in last 4m", nil, []span{{50 * time.Minute, 54*time.Minute + ms}, {65 * time.Minute, 69*time.Minute + ms}, {100 * time.Minute, 104*time.Minute + ms}}},
		{"low run", "no glucose_reading for 20m", nil, []span{{-60 * time.Minute, 0}, {140 * time.Minute, 240 * time.Minute}}},
		{"low run", "no glucose", nil, []span{{-60 * time.Minute, 0}, {132*time.Minute + ms, 240 * time.Minute}}},
		{"empty", "glucose < 70", nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.fixture+"/"+tt.rule+"/"+list(Variables(mustParse(t, tt.rule)), ""), func(t *testing.T) {
			s := fixtures[tt.fixture]()
			var want []Period
			for _, span := range tt.want {
				want = append(want, Period{From: noon.Add(span.from), To: noon.Add(span.to)})
			}
			got, err := s.Periods(mustParse(t, tt.rule), tt.vars)
			require.NoError(t, err)
			require.Equal(t, want, got)
		})
	}
}

// What a change would have changed in history: each time the answer differs, with what it was and what it is
func TestWhatAChangeWouldHaveChanged(t *testing.T) {
	type change struct {
		span
		before, after Truth
	}
	low10, low20 := "glucose < $low for 10m", "glucose < $low for 20m"
	tests := []struct {
		name       string
		before     string
		beforeVars Vars
		after      string
		afterVars  Vars
		want       []change
		among      bool // the changes wanted are among those there are
	}{
		{"nothing changes", low10, Vars{"low": 70}, low10, Vars{"low": 70}, nil, false},
		{"a setting: a low of 75 for 70 is active 20 minutes sooner", low10, Vars{"low": 70}, low10, Vars{"low": 75},
			[]change{{span{50 * time.Minute, 70 * time.Minute}, False, True}}, false},
		// A low of 80 is also active to the last reading and the 12 minutes it is held. For the 10 minutes after
		// that it is not known, where a low of 70 is known not to be active by the readings of 76.
		{"a setting: a low of 80 for 70", low10, Vars{"low": 70}, low10, Vars{"low": 80},
			[]change{{span{50 * time.Minute, 70 * time.Minute}, False, True}, {span{80 * time.Minute, 132*time.Minute + ms}, False, True},
				{span{132*time.Minute + ms, 142*time.Minute + ms}, False, Unknown}}, false},
		{"a setting, the other way", low10, Vars{"low": 75}, low10, Vars{"low": 70}, []change{{span{50 * time.Minute, 70 * time.Minute}, True, False}}, false},
		{"the rule: 20 minutes for 10 is never active here", low10, Vars{"low": 70}, low20, Vars{"low": 70},
			[]change{{span{70 * time.Minute, 80 * time.Minute}, True, False}}, true},
		{"the rule: another metric", "carbs", nil, "carbs and glucose < 70", nil, []change{{span{50 * time.Minute, 50*time.Minute + ms}, True, False}, {span{100 * time.Minute, 100*time.Minute + ms}, True, False}}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := fixtures["low run"]()
			var want []Change
			for _, c := range tt.want {
				want = append(want, Change{Period: Period{From: noon.Add(c.from), To: noon.Add(c.to)}, Before: c.before, After: c.after})
			}
			got, err := s.Compare(mustParse(t, tt.before), tt.beforeVars, mustParse(t, tt.after), tt.afterVars)
			require.NoError(t, err)
			if tt.among {
				require.Subset(t, got, want)
				return
			}
			require.Equal(t, want, got)
		})
	}
}

// What a change to rules, or to their variables, would have changed at the times of records: each whose first rule
// that is true has another name
func TestWhatAChangeWouldHaveRenamed(t *testing.T) {
	type renamed struct {
		minute        int
		before, after string
	}
	range70, range75 := Vars{"low": 70, "high": 180, "near_low": 71}, Vars{"low": 75, "high": 180, "near_low": 76}
	// The rules that suggest a reason for a few carbs: low under the range, and prevent-low near it or while falling
	suggestions := MustRules("low", "carbs <= 20 and glucose < $low",
		"prevent-low", "carbs <= 20 and (glucose < $near_low or (delta(glucose[15m]) <= -15 and glucose <= $high))")
	always := append(MustRules("low", "carbs and glucose < 75"), suggestions...)
	tests := []struct {
		name       string
		beforeVars Vars
		after      Rules
		afterVars  Vars
		want       []renamed
	}{
		{"nothing changes", range70, suggestions, range70, nil},
		// The carbs at 50 minutes, while glucose is 72 and falling, prevent a low with a low of 70 and treat one
		// with a low of 75
		{"a setting: a low of 75 for 70", range70, suggestions, range75, []renamed{{50, "prevent-low", "low"}}},
		{"the rules: carbs under 75 are always low", range70, always, range70, []renamed{{50, "prevent-low", "low"}}},
		{"the rules: none", range70, Rules{}, range70, []renamed{{50, "prevent-low", ""}, {65, "low", ""}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := fixtures["low run"]()
			records := []time.Time{noon.Add(minutes(50)), noon.Add(minutes(65)), noon.Add(minutes(100))}
			var want []Renamed
			for _, r := range tt.want {
				want = append(want, Renamed{At: noon.Add(minutes(r.minute)), Before: r.before, After: r.after})
			}
			got, err := suggestions.Compare(s, records, tt.beforeVars, tt.after, tt.afterVars)
			require.NoError(t, err)
			require.Equal(t, want, got)
		})
	}
}
