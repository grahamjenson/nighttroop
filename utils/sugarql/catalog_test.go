package sugarql

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/utils/reasons"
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

// Each suggestion rule suggests what the code of today (reasons.Suggest) does, for the same record: the events are
// minutes from the record, and the Record is what today's code is given of them
func TestSuggestionRulesAreTheSuggestionsOfToday(t *testing.T) {
	type event struct {
		metric string
		minute int
		value  float64
	}
	glucose := func(values ...float64) []event {
		var events []event
		for i, value := range values {
			events = append(events, event{Glucose, 5 * (i + 1 - len(values)), value})
		}
		return events
	}
	mgdl := func(v float64) *float64 { return &v }
	within := func(m int) *time.Duration { d := minutes(m); return &d }
	night := time.Date(2026, 1, 2, 2, 0, 0, 0, time.UTC)
	tests := []struct {
		name   string
		at     time.Time
		events []event
		record reasons.Record
		want   string
	}{
		{"carbs with a dose 5 minutes after", noon, append(glucose(120), event{Carbs, 0, 45}, event{Insulin, 5, 4}),
			reasons.Record{Carbs: 45, Mgdl: mgdl(120), PairedWithin: within(5)}, reasons.Meal},
		{"a dose with carbs 5 minutes before", noon, append(glucose(120), event{Insulin, 0, 4}, event{Carbs, -5, 45}),
			reasons.Record{Units: 4, Mgdl: mgdl(120), PairedWithin: within(5)}, reasons.Meal},
		{"a dose 25 minutes before its carbs", noon, append(glucose(140), event{Insulin, 0, 4}, event{Carbs, 25, 45}),
			reasons.Record{Units: 4, Mgdl: mgdl(140), PairedWithin: within(25), DoseFirst: true}, reasons.Meal},
		{"carbs 25 minutes after their dose", noon, append(glucose(140), event{Carbs, 0, 45}, event{Insulin, -25, 4}),
			reasons.Record{Carbs: 45, Mgdl: mgdl(140), PairedWithin: within(25), DoseFirst: true}, reasons.Meal},
		{"a dose 25 minutes after carbs while high", noon, append(glucose(240), event{Insulin, 0, 2}, event{Carbs, -25, 45}),
			reasons.Record{Units: 2, Mgdl: mgdl(240), PairedWithin: within(25)}, ""},
		{"a small dose after a site change", noon, append(glucose(240), event{Insulin, 0, 0.5}, event{SiteChange, -10, 1}),
			reasons.Record{Units: 0.5, Mgdl: mgdl(240), AfterSiteChange: true}, reasons.Prime},
		{"a large dose after a site change", noon, append(glucose(240), event{Insulin, 0, 6}, event{SiteChange, -10, 1}),
			reasons.Record{Units: 6, Mgdl: mgdl(240), AfterSiteChange: true}, reasons.TreatHigh},
		{"a few carbs alone while low", noon, append(glucose(62), event{Carbs, 0, 15}),
			reasons.Record{Carbs: 15, Mgdl: mgdl(62)}, reasons.TreatLow},
		{"a few carbs alone near the low", noon, append(glucose(85), event{Carbs, 0, 15}),
			reasons.Record{Carbs: 15, Mgdl: mgdl(85)}, reasons.PreventLow},
		{"a few carbs alone while falling in range", noon, append(glucose(165, 150, 135, 120), event{Carbs, 0, 10}),
			reasons.Record{Carbs: 10, Mgdl: mgdl(120), Falling: true}, reasons.PreventLow},
		{"a few carbs alone while steady in range", noon, append(glucose(120, 121, 120, 120), event{Carbs, 0, 10}),
			reasons.Record{Carbs: 10, Mgdl: mgdl(120)}, ""},
		{"a few carbs alone while high", noon, append(glucose(240), event{Carbs, 0, 10}),
			reasons.Record{Carbs: 10, Mgdl: mgdl(240)}, reasons.TreatHigh},
		{"a few carbs alone with no glucose", noon, []event{{Carbs, 0, 10}}, reasons.Record{Carbs: 10}, ""},
		{"more carbs alone in range", noon, append(glucose(120), event{Carbs, 0, 45}),
			reasons.Record{Carbs: 45, Mgdl: mgdl(120)}, reasons.Meal},
		{"more carbs alone with no glucose", noon, []event{{Carbs, 0, 45}}, reasons.Record{Carbs: 45}, reasons.Meal},
		{"more carbs alone while low", noon, append(glucose(62), event{Carbs, 0, 45}),
			reasons.Record{Carbs: 45, Mgdl: mgdl(62)}, ""},
		{"a dose alone while high", noon, append(glucose(240), event{Insulin, 0, 2}),
			reasons.Record{Units: 2, Mgdl: mgdl(240)}, reasons.TreatHigh},
		{"a dose alone in range with carbs on board", noon, append(glucose(140), event{Insulin, 0, 2}, event{COB, 0, 25}),
			reasons.Record{Units: 2, Mgdl: mgdl(140), COB: mgdl(25)}, reasons.Meal},
		{"a dose alone in range while rising", noon, append(glucose(115, 130, 145, 160), event{Insulin, 0, 1}),
			reasons.Record{Units: 1, Mgdl: mgdl(160), Rising: true}, reasons.PreventHigh},
		{"a dose alone in range while steady", noon, append(glucose(140, 141, 140, 140), event{Insulin, 0, 1}),
			reasons.Record{Units: 1, Mgdl: mgdl(140)}, ""},
		{"a few carbs alone in the night with no glucose", night, []event{{Carbs, 0, 15}},
			reasons.Record{Carbs: 15, Night: true}, reasons.TreatLow},
		{"a few carbs alone in the night in range", night, append(glucose(120), event{Carbs, 0, 15}),
			reasons.Record{Carbs: 15, Mgdl: mgdl(120), Night: true}, reasons.PreventLow},
		{"a dose alone in the night with no glucose", night, []event{{Insulin, 0, 1}},
			reasons.Record{Units: 1, Night: true}, reasons.TreatHigh},
		{"a dose alone in the night in range", night, append(glucose(140), event{Insulin, 0, 1}),
			reasons.Record{Units: 1, Mgdl: mgdl(140), Night: true}, reasons.PreventHigh},
		{"carbs with a dose in the night", night, []event{{Carbs, 0, 30}, {Insulin, 0, 3}},
			reasons.Record{Carbs: 30, PairedWithin: within(0), Night: true}, reasons.Meal},
	}
	vars := Vars{"low": 70, "high": 180, "near_low": 90}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := series(tt.at)
			for _, e := range tt.events {
				switch at := tt.at.Add(minutes(e.minute)); e.metric {
				case Glucose:
					s.Add(GlucoseReading, at, e.value)
				case COB:
					s.Set(COB, at, e.value)
				default:
					s.Add(e.metric, at, e.value)
				}
			}
			tt.record.At, tt.record.LowMgdl, tt.record.HighMgdl = tt.at, 70, 180
			require.Equal(t, tt.want, reasons.Suggest(tt.record), "today's code")
			require.Equal(t, tt.want, first(t, SuggestionRules, s, tt.at, vars), "the rules")
		})
	}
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
