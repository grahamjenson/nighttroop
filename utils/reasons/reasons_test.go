package reasons

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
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

func TestSuggest(t *testing.T) {
	at := func(mgdl float64) *float64 { return &mgdl }
	within := func(d time.Duration) *time.Duration { return &d }
	base := Record{LowMgdl: 70, HighMgdl: 180}
	tests := []struct {
		name   string
		change func(*Record)
		want   string
	}{
		{"carbs with a dose 5 minutes away are a meal", func(r *Record) { r.Carbs, r.PairedWithin, r.Mgdl = 45, within(5 * time.Minute), at(60) }, Meal},
		{"a dose with carbs 15 minutes away is a meal", func(r *Record) { r.Units, r.PairedWithin, r.Mgdl = 4, within(15 * time.Minute), at(250) }, Meal},
		{"a few carbs alone while low treat a low", func(r *Record) { r.Carbs, r.Mgdl = 15, at(62) }, TreatLow},
		{"a few carbs alone just above low prevent one", func(r *Record) { r.Carbs, r.Mgdl = 15, at(85) }, PreventLow},
		{"a few carbs alone while falling in range prevent one", func(r *Record) { r.Carbs, r.Mgdl, r.Falling = 10, at(120), true }, PreventLow},
		{"a few carbs alone while steady in range say nothing", func(r *Record) { r.Carbs, r.Mgdl = 10, at(120) }, ""},
		{"many carbs alone while low say nothing", func(r *Record) { r.Carbs, r.Mgdl = 60, at(62) }, ""},
		{"a few carbs 20 minutes from a dose say nothing", func(r *Record) { r.Carbs, r.Mgdl, r.PairedWithin = 15, at(62), within(20 * time.Minute) }, ""},
		{"carbs alone while high are against the high", func(r *Record) { r.Carbs, r.Mgdl = 20, at(240) }, TreatHigh},
		{"many carbs alone while high are a meal a loop doses for", func(r *Record) { r.Carbs, r.Mgdl = 60, at(240) }, Meal},
		{"many carbs alone in range are a meal a loop doses for", func(r *Record) { r.Carbs, r.Mgdl = 45, at(120) }, Meal},
		{"many carbs alone with no glucose are a meal", func(r *Record) { r.Carbs = 45 }, Meal},
		{"a dose 25 minutes before its carbs is the meal's", func(r *Record) { r.Units, r.Mgdl, r.PairedWithin, r.DoseFirst = 4, at(140), within(25 * time.Minute), true }, Meal},
		{"carbs 25 minutes after their dose are a meal", func(r *Record) { r.Carbs, r.Mgdl, r.PairedWithin, r.DoseFirst = 45, at(140), within(25 * time.Minute), true }, Meal},
		{"a dose 25 minutes after carbs is not paired or alone", func(r *Record) { r.Units, r.Mgdl, r.PairedWithin = 2, at(240), within(25 * time.Minute) }, ""},
		{"a dose alone in range with carbs on board is for the meal", func(r *Record) { r.Units, r.Mgdl, r.COB = 2, at(140), at(25) }, Meal},
		{"a dose alone while high with carbs on board treats the high", func(r *Record) { r.Units, r.Mgdl, r.COB = 2, at(240), at(25) }, TreatHigh},
		{"a dose alone in range with few carbs on board says nothing", func(r *Record) { r.Units, r.Mgdl, r.COB = 2, at(140), at(4) }, ""},
		{"a dose alone in range while rising prevents a high", func(r *Record) { r.Units, r.Mgdl, r.Rising = 1, at(160), true }, PreventHigh},
		{"a dose alone below the range while rising says nothing", func(r *Record) { r.Units, r.Mgdl, r.Rising = 1, at(60), true }, ""},
		{"a few carbs alone while high and falling are still against the high", func(r *Record) { r.Carbs, r.Mgdl, r.Falling = 10, at(240), true }, TreatHigh},
		{"a large dose after a site change is not a prime", func(r *Record) { r.Units, r.Mgdl, r.AfterSiteChange = 6, at(240), true }, TreatHigh},
		{"carbs with a dose while high are a meal", func(r *Record) { r.Carbs, r.Mgdl, r.PairedWithin = 20, at(240), within(5 * time.Minute) }, Meal},
		{"a dose alone while high treats a high", func(r *Record) { r.Units, r.Mgdl = 2, at(240) }, TreatHigh},
		{"a dose with carbs an hour away while high treats a high", func(r *Record) { r.Units, r.Mgdl, r.PairedWithin = 2, at(240), within(time.Hour) }, TreatHigh},
		{"a dose alone in range says nothing", func(r *Record) { r.Units, r.Mgdl = 2, at(140) }, ""},
		{"a dose after a site change is a prime", func(r *Record) { r.Units, r.Mgdl, r.AfterSiteChange = 0.7, at(240), true }, Prime},
		{"with no glucose it says nothing", func(r *Record) { r.Carbs = 15 }, ""},
		{"a few carbs alone in the night with no glucose treat a low", func(r *Record) { r.Carbs, r.Night = 15, true }, TreatLow},
		{"a few carbs alone in the night while steady in range prevent a low", func(r *Record) { r.Carbs, r.Mgdl, r.Night = 10, at(120), true }, PreventLow},
		{"a dose alone in the night with no glucose treats a high", func(r *Record) { r.Units, r.Night = 1, true }, TreatHigh},
		{"a dose alone in the night in range prevents a high", func(r *Record) { r.Units, r.Mgdl, r.Night = 1, at(140), true }, PreventHigh},
		{"many carbs alone in the night are a meal", func(r *Record) { r.Carbs, r.Night = 60, true }, Meal},
		{"carbs with a dose in the night are still a meal", func(r *Record) { r.Carbs, r.PairedWithin, r.Night = 30, within(0), true }, Meal},
		{"carbs with a dose and no glucose are still a meal", func(r *Record) { r.Carbs, r.PairedWithin = 30, within(0) }, Meal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			record := base
			tt.change(&record)
			require.Equal(t, tt.want, Suggest(record))
		})
	}
	require.True(t, IsNight(time.Date(2026, 1, 2, 2, 0, 0, 0, time.UTC)))
	require.True(t, IsNight(time.Date(2026, 1, 2, 5, 59, 0, 0, time.UTC)))
	require.False(t, IsNight(time.Date(2026, 1, 2, 6, 0, 0, 0, time.UTC)))
	require.False(t, IsNight(time.Date(2026, 1, 2, 23, 0, 0, 0, time.UTC)))
}
