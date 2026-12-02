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

// Each alarm's rule is active when its alarm is to be, for readings each 5 minutes. The alarms are checked by these
// rules (utils/alarms), whose tests have the rest of what an alarm does.
func TestAlarmRulesAreTheAlarmsOfToday(t *testing.T) {
	vars := Vars{"urgent_low": 54, "low": 70, "low_minutes": 15, "high": 180, "high_minutes": 30, "urgent_high": 250,
		"rise": 30, "rise_minutes": 15, "drop": 30, "drop_minutes": 15, "predict_minutes": 30, "no_data_minutes": 20}
	kinds := []string{"urgent_low", "low", "predicted_low", "urgent_high", "high", "fast_rise", "fast_drop", "no_data"}
	// The readings, the oldest first, each 5 minutes; 0 is a reading that did not come. Now is after minutes after
	// the newest.
	tests := []struct {
		name     string
		readings []float64
		after    int
		active   []string
	}{
		{"steady in range", []float64{100, 101, 100, 99, 100, 100, 101, 100}, 1, nil},
		{"no readings", nil, 0, nil},
		{"one reading under the urgent low", []float64{50}, 1, []string{"urgent_low"}},
		{"just low", []float64{100, 100, 65}, 1, []string{"fast_drop", "predicted_low"}},
		{"low for 20 minutes", []float64{100, 90, 65, 64, 63, 62, 61}, 1, []string{"low", "predicted_low"}},
		{"low for 20 minutes with a reading that did not come", []float64{100, 65, 64, 0, 63, 62}, 1, []string{"low", "predicted_low"}},
		{"urgent low", []float64{80, 70, 60, 50}, 1, []string{"urgent_low", "fast_drop", "predicted_low"}},
		{"high for 35 minutes", []float64{190, 191, 190, 192, 190, 191, 190, 190}, 1, []string{"high"}},
		{"high for 10 minutes", []float64{150, 150, 190, 190, 190}, 1, []string{"fast_rise"}},
		{"urgent high", []float64{240, 245, 250, 255, 260, 262, 263, 264}, 1, []string{"urgent_high", "high"}},
		{"rising fast", []float64{100, 110, 125, 140}, 1, []string{"fast_rise"}},
		{"falling fast to a low", []float64{140, 125, 110, 95}, 1, []string{"fast_drop", "predicted_low"}},
		{"falling slowly to a low", []float64{100, 96, 92, 88}, 1, []string{"predicted_low"}},
		{"no reading for 30 minutes", []float64{100, 100, 100}, 30, []string{"no_data"}},
		{"no reading for 10 minutes", []float64{100, 100, 100}, 10, nil},
		{"low, then no reading for 30 minutes", []float64{65, 64, 63, 62}, 30, []string{"low", "predicted_low", "no_data"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			newest := noon
			now := newest.Add(minutes(tt.after))
			s := New(now.Add(-6*time.Hour), now, time.UTC)
			for i, mgdl := range tt.readings {
				if at := newest.Add(minutes(5 * (i + 1 - len(tt.readings)))); mgdl > 0 {
					s.Add(GlucoseReading, at, mgdl)
				}
			}
			var active []string
			for _, kind := range kinds {
				// A rule of glucose is asked at the newest reading, and no data now
				query, is := rule(t, AlarmRules, kind), false
				if at, has := s.Newest(Glucose); kind == "no_data" {
					is = isNow(t, s, query, vars)
				} else if has {
					is = isAt(t, s, query, at, vars)
				}
				if is {
					active = append(active, kind)
				}
			}
			require.ElementsMatch(t, tt.active, active)
		})
	}
}

// The device battery rule is asked of each device's statuses: a low battery that is not charging, or no status for
// the minutes, after at least one. The alarm is active if it is of any device.
func TestDeviceBatteryRule(t *testing.T) {
	vars, query := Vars{"percent": 20, "battery_minutes": 30}, rule(t, AlarmRules, "device_battery")
	type status struct {
		ago               int
		battery, charging float64
	}
	tests := []struct {
		name    string
		devices map[string]status
		want    bool
	}{
		{"a full battery", map[string]status{"phone": {5, 80, 0}}, false},
		{"a low battery", map[string]status{"phone": {5, 15, 0}}, true},
		{"a low battery that charges", map[string]status{"phone": {5, 15, 1}}, false},
		{"no status for 45 minutes", map[string]status{"phone": {45, 80, 0}}, true},
		{"no status ever", nil, false},
		{"a low phone that charges and a full pump that does not", map[string]status{"phone": {5, 15, 1}, "pump": {5, 80, 0}}, false},
		{"a full phone that charges and a low pump that does not", map[string]status{"phone": {5, 80, 1}, "pump": {5, 15, 0}}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := series(noon)
			for device, status := range tt.devices {
				at := noon.Add(minutes(60 - status.ago))
				s.Add(DeviceStatus, at, 1, "device", device)
				s.Set(Battery, at, status.battery, "device", device)
				s.Set(Charging, at, status.charging, "device", device)
			}
			active := false
			for _, device := range s.Values("device") {
				active = active || isNow(t, s.With("device", device), query, vars)
			}
			require.Equal(t, tt.want, active)
		})
	}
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
