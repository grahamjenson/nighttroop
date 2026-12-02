package reasons

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/utils/sugarql"
)

func TestKindOf(t *testing.T) {
	for reason, want := range map[string]Kind{"low": Low, "prevent-low": Low, "high": High, "prevent-high": High, "meal": None, "exercise": None,
		"prime": None, "other": None, "Hypo": Unknown, "lunch": Unknown, "": Unknown} {
		require.Equal(t, want, KindOf(&reason), reason)
	}
	require.Equal(t, Unknown, KindOf(nil))
	// Every reserved reason has a kind, and what a person can give carbs and insulin is reserved
	for _, reason := range append(append(append([]string{}, Reserved...), ForCarbs...), ForInsulin...) {
		require.NotEqual(t, Unknown, KindOf(&reason), reason)
	}
}

// What an app sends is of a reserved reason, or of none
func TestFromApp(t *testing.T) {
	tests := map[string]string{
		// AAPS's temp target reasons
		"Hypo": TreatLow, "Eating Soon": EatingSoon, "Activity": Exercise, "Automation": Automation, "Custom": "", "Wear": "",
		// Loop's overrides: its own, and presets a person named
		"Custom Override": "", "Pre-Meal": EatingSoon, "🏃 Running": Exercise, "⚽️ Run & Gym": Exercise, "😴 Sleep": Sleep, "Sick": Sick,
		"Sick day": Sick, "Night shift": Sleep, "Workout": Exercise, "Exercise": Exercise,
		// A word that only starts as one, and ones it does not know
		"Illness": "", "Grilling": "", "Pizza": "", "lunch": "", "": "",
		// A reserved reason is itself, in any case
		"prevent-low": PreventLow, "MEAL": Meal,
	}
	for app, want := range tests {
		got, ok := FromApp(app)
		require.Equal(t, want, got, app)
		require.Equal(t, want != "", ok, app)
	}
}

// The reason the rules suggest for the record at a time, from what is near it. The events are minutes from the
// record, with glucose readings each 5 minutes up to it. The range is 70 to 180 mg/dL.
func TestSuggest(t *testing.T) {
	noon, night := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC), time.Date(2026, 1, 2, 2, 0, 0, 0, time.UTC)
	type event struct {
		metric string
		minute int
		value  float64
	}
	glucose := func(values ...float64) []event {
		var events []event
		for i, value := range values {
			events = append(events, event{sugarql.GlucoseReading, 5 * (i + 1 - len(values)), value})
		}
		return events
	}
	carbs := func(minute int, grams float64) event { return event{sugarql.Carbs, minute, grams} }
	dose := func(minute int, units float64) event { return event{sugarql.Insulin, minute, units} }
	tests := []struct {
		name   string
		at     time.Time
		events []event
		want   string
	}{
		// Carbs and a dose near each other are a meal, whatever glucose is
		{"carbs with a dose 5 minutes after", noon, append(glucose(60), carbs(0, 45), dose(5, 4)), Meal},
		{"a dose with carbs 5 minutes before", noon, append(glucose(120), dose(0, 4), carbs(-5, 45)), Meal},
		{"a dose with carbs 15 minutes before", noon, append(glucose(250), dose(0, 4), carbs(-15, 45)), Meal},
		{"carbs with a dose 15 minutes after", noon, append(glucose(250), carbs(0, 20), dose(15, 4)), Meal},
		{"a dose 25 minutes before its carbs", noon, append(glucose(140), dose(0, 4), carbs(25, 45)), Meal},
		{"carbs 25 minutes after their dose", noon, append(glucose(140), carbs(0, 45), dose(-25, 4)), Meal},
		{"carbs with a dose at the same time in the night", night, []event{carbs(0, 30), dose(0, 3)}, Meal},
		{"carbs with a dose at the same time and no glucose", noon, []event{carbs(0, 30), dose(0, 3)}, Meal},
		// Neither a meal nor alone: the other is more than 15 minutes after, and 30 or less away
		{"a dose 25 minutes after carbs while high", noon, append(glucose(240), dose(0, 2), carbs(-25, 45)), ""},
		{"a few carbs 20 minutes before a dose while low", noon, append(glucose(62), carbs(0, 15), dose(20, 2)), ""},
		// A prime
		{"a small dose after a site change", noon, append(glucose(240), dose(0, 0.5), event{sugarql.SiteChange, -10, 1}), Prime},
		{"a large dose after a site change", noon, append(glucose(240), dose(0, 6), event{sugarql.SiteChange, -10, 1}), TreatHigh},
		{"a small dose 20 minutes after a site change", noon, append(glucose(240), dose(0, 0.5), event{sugarql.SiteChange, -20, 1}), TreatHigh},
		// A few carbs alone
		{"a few carbs alone while low", noon, append(glucose(62), carbs(0, 15)), TreatLow},
		{"a few carbs alone near the low", noon, append(glucose(85), carbs(0, 15)), PreventLow},
		{"a few carbs alone while falling in range", noon, append(glucose(165, 150, 135, 120), carbs(0, 10)), PreventLow},
		{"a few carbs alone while steady in range", noon, append(glucose(120, 121, 120, 120), carbs(0, 10)), ""},
		{"a few carbs alone while high", noon, append(glucose(240), carbs(0, 20)), TreatHigh},
		{"a few carbs alone while high and falling", noon, append(glucose(285, 270, 255, 240), carbs(0, 10)), TreatHigh},
		{"a few carbs alone with no glucose", noon, []event{carbs(0, 15)}, ""},
		{"a few carbs alone with a reading 13 minutes before", noon, []event{{sugarql.GlucoseReading, -13, 62}, carbs(0, 15)}, ""},
		// More carbs alone
		{"more carbs alone in range", noon, append(glucose(120), carbs(0, 45)), Meal},
		{"more carbs alone while high", noon, append(glucose(240), carbs(0, 60)), Meal},
		{"more carbs alone with no glucose", noon, []event{carbs(0, 45)}, Meal},
		{"more carbs alone while low", noon, append(glucose(62), carbs(0, 60)), ""},
		{"more carbs alone in the night", night, []event{carbs(0, 60)}, Meal},
		// A dose alone
		{"a dose alone while high", noon, append(glucose(240), dose(0, 2)), TreatHigh},
		{"a dose with carbs an hour before while high", noon, append(glucose(240), dose(0, 2), carbs(-60, 45)), TreatHigh},
		{"a dose alone in range", noon, append(glucose(140, 141, 140, 140), dose(0, 2)), ""},
		{"a dose alone in range with carbs on board", noon, append(glucose(140), dose(0, 2), event{sugarql.COB, 0, 25}), Meal},
		{"a dose alone while high with carbs on board", noon, append(glucose(240), dose(0, 2), event{sugarql.COB, 0, 25}), TreatHigh},
		{"a dose alone in range with few carbs on board", noon, append(glucose(140), dose(0, 2), event{sugarql.COB, 0, 4}), ""},
		{"a dose alone in range while rising", noon, append(glucose(115, 130, 145, 160), dose(0, 1)), PreventHigh},
		{"a dose alone below the range while rising", noon, append(glucose(15, 30, 45, 60), dose(0, 1)), ""},
		// In the night a few carbs alone or a dose alone are an intervention
		{"a few carbs alone in the night with no glucose", night, []event{carbs(0, 15)}, TreatLow},
		{"a few carbs alone in the night while steady in range", night, append(glucose(120), carbs(0, 10)), PreventLow},
		{"a dose alone in the night with no glucose", night, []event{dose(0, 1)}, TreatHigh},
		{"a dose alone in the night in range", night, append(glucose(140), dose(0, 1)), PreventHigh},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := sugarql.New(tt.at.Add(-6*time.Hour), tt.at.Add(2*time.Hour), time.UTC)
			for _, e := range tt.events {
				switch at := tt.at.Add(time.Duration(e.minute) * time.Minute); e.metric {
				case sugarql.GlucoseReading, sugarql.COB:
					s.Set(e.metric, at, e.value)
				default:
					s.Add(e.metric, at, e.value)
				}
			}
			got, err := Suggest(s, tt.at, 70, 180)
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
	require.True(t, IsNight(time.Date(2026, 1, 2, 2, 0, 0, 0, time.UTC)))
	require.True(t, IsNight(time.Date(2026, 1, 2, 5, 59, 0, 0, time.UTC)))
	require.False(t, IsNight(time.Date(2026, 1, 2, 6, 0, 0, 0, time.UTC)))
	require.False(t, IsNight(time.Date(2026, 1, 2, 23, 0, 0, 0, time.UTC)))
	// Each rule is named by a reserved reason, and reads back from its string
	for _, rule := range Rules {
		require.True(t, IsReserved(rule.Name), rule.Name)
		read, err := sugarql.Parse(rule.Query.String())
		require.NoError(t, err, rule.Query.String())
		require.Equal(t, rule.Query, read)
	}
}
