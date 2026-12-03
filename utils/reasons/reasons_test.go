package reasons

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/utils/settings"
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

// The reason the signals suggest for the record at a time, from what is near it. The events are minutes from the
// record, with glucose readings each 5 minutes up to it. The settings are the defaults, with the range 70 to 180
// mg/dL: the low alarm is after 5 minutes under 70, the high after 30 over 180, and the urgent high over 270.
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
	v := settings.DefaultValues()
	v.Range.LowMgdl, v.Range.HighMgdl = 70, 180
	signals := SignalsOf(v)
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
		// Neither a meal nor alone, as the other is more than 15 minutes after and 30 or less away, so the alarm says
		{"a dose 25 minutes after carbs while high", noon, append(glucose(240), dose(0, 2), carbs(-25, 45)), TreatHigh},
		{"a few carbs 20 minutes before a dose while low", noon, append(glucose(62), carbs(0, 15), dose(20, 2)), TreatLow},
		{"a dose 25 minutes after carbs in range", noon, append(glucose(140), dose(0, 2), carbs(-25, 45)), ""},
		// A prime
		{"a small dose after a site change", noon, append(glucose(240), dose(0, 0.5), event{sugarql.SiteChange, -10, 1}), Prime},
		{"a large dose after a site change", noon, append(glucose(240), dose(0, 6), event{sugarql.SiteChange, -10, 1}), TreatHigh},
		{"a small dose 20 minutes after a site change", noon, append(glucose(240), dose(0, 0.5), event{sugarql.SiteChange, -20, 1}), TreatHigh},
		// A few carbs alone
		{"a few carbs alone while low", noon, append(glucose(62), carbs(0, 15)), TreatLow},
		{"a few carbs alone near the low", noon, append(glucose(85), carbs(0, 15)), PreventLow},
		{"a few carbs alone while low and predicted lower", noon, append(glucose(76, 59), carbs(0, 15)), TreatLow},
		{"a dose alone while high and rising", noon, append(glucose(195, 210, 225, 240), dose(0, 2)), TreatHigh},
		{"a few carbs alone while falling in range", noon, append(glucose(165, 150, 135, 120), carbs(0, 10)), PreventLow},
		{"a few carbs alone while steady in range", noon, append(glucose(120, 121, 120, 120), carbs(0, 10)), ""},
		{"a few carbs alone while high", noon, append(glucose(240), carbs(0, 20)), TreatHigh},
		{"a few carbs alone while high and falling", noon, append(glucose(285, 270, 255, 240), carbs(0, 10)), TreatHigh},
		{"a few carbs alone with no glucose", noon, []event{carbs(0, 15)}, ""},
		// The reading is too old to be glucose now, but the low alarm was in the 20 minutes before
		{"a few carbs alone with a low reading 13 minutes before", noon, []event{{sugarql.GlucoseReading, -13, 62}, carbs(0, 15)}, TreatLow},
		{"a few carbs alone with a low reading 35 minutes before", noon, []event{{sugarql.GlucoseReading, -35, 62}, carbs(0, 15)}, ""},
		// More carbs alone
		{"more carbs alone in range", noon, append(glucose(120), carbs(0, 45)), Meal},
		{"more carbs alone while high", noon, append(glucose(240), carbs(0, 60)), Meal},
		{"more carbs alone with no glucose", noon, []event{carbs(0, 45)}, Meal},
		{"more carbs alone while low", noon, append(glucose(62), carbs(0, 60)), TreatLow},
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
		{"a few carbs alone in the night while high", night, append(glucose(240), carbs(0, 10)), TreatHigh},
		// An alarm near a record: the low or high alarm before it, or glucose falling or rising fast
		{"a few carbs alone after a low alarm, back in range", noon, append(glucose(62, 66, 80, 95), carbs(0, 15)), TreatLow},
		{"a few carbs alone falling fast in range", noon, append(glucose(150, 140, 125, 110), carbs(0, 10)), PreventLow},
		{"a dose alone after a high alarm, back in range", noon, append(glucose(200, 195, 185, 175), dose(0, 2)), TreatHigh},
		{"a dose alone while urgent high", noon, append(glucose(290), dose(0, 2)), TreatHigh},
		{"a dose alone rising fast out of the low", noon, append(glucose(50, 60, 70, 80), dose(0, 1)), PreventHigh},
		// The signals of a meal outweigh an alarm's, and a reason that ties with another is not suggested
		{"a meal while urgent high", noon, append(glucose(290), dose(0, 6), carbs(-5, 60)), Meal},
		{"more carbs alone after a low alarm, back in range", noon, append(glucose(62, 66, 80, 95), carbs(0, 30)), ""},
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
			got, err := signals.Suggest(s, tt.at)
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
	require.True(t, IsNight(time.Date(2026, 1, 2, 2, 0, 0, 0, time.UTC)))
	require.True(t, IsNight(time.Date(2026, 1, 2, 5, 59, 0, 0, time.UTC)))
	require.False(t, IsNight(time.Date(2026, 1, 2, 6, 0, 0, 0, time.UTC)))
	require.False(t, IsNight(time.Date(2026, 1, 2, 23, 0, 0, 0, time.UTC)))
	// Each signal is of a reserved reason, reads back from its string, and has the variables it names
	require.Len(t, signals, len(RangeSignals)+7)
	for _, signal := range signals {
		require.True(t, IsReserved(signal.Reason), signal.Reason)
		read, err := sugarql.Parse(signal.Query.String())
		require.NoError(t, err, signal.Query.String())
		require.Equal(t, signal.Query, read)
		_, err = sugarql.New(noon, noon, time.UTC).Ask(signal.Query, noon, signal.Vars)
		require.NoError(t, err, signal.Query.String())
	}
}

// The reasons the signals rank for a record, and the one they suggest: each reason with a weight, the most first,
// and those with the same weight as Reserved has them. The first is suggested when it has at least the least weight
// and more than the second. The record is 15 g of carbs, so a signal of carbs is true and one of insulin is not.
func TestRank(t *testing.T) {
	noon := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	is, not := func(reason string, weight float64) Signal { return signal(reason, weight, "carbs") },
		func(reason string, weight float64) Signal { return signal(reason, weight, "insulin") }
	v := settings.DefaultValues()
	v.Range.LowMgdl, v.Range.HighMgdl = 70, 180
	tests := []struct {
		name      string
		signals   Signals
		glucose   []float64
		ranked    []string
		suggested string
	}{
		{"no signals", Signals{}, nil, []string{}, ""},
		{"none true", Signals{not(Meal, strong), not(TreatLow, weak)}, nil, []string{}, ""},
		{"one true", Signals{is(Meal, weak), not(TreatLow, sure)}, nil, []string{Meal}, Meal},
		{"the most weight is first", Signals{is(Other, weak), is(Meal, strong), is(TreatLow, sure)}, nil, []string{TreatLow, Meal, Other}, TreatLow},
		{"the weights of a reason are summed", Signals{is(TreatLow, strong), is(Meal, weak), is(Meal, weak), is(Meal, weak)}, nil, []string{Meal, TreatLow}, Meal},
		{"a tie is in the order of Reserved, with none suggested", Signals{is(Meal, weak), is(PreventLow, weak), is(TreatLow, weak)}, nil,
			[]string{TreatLow, PreventLow, Meal}, ""},
		{"a tie of the second and third does not stop the suggestion", Signals{is(Other, weak), is(Meal, strong), is(TreatHigh, weak)}, nil,
			[]string{Meal, TreatHigh, Other}, Meal},
		{"less than the least weight is ranked, not suggested", Signals{is(TreatLow, weak/2)}, nil, []string{TreatLow}, ""},
		{"less than the least weight is after the suggested", Signals{is(TreatLow, weak/2), is(Exercise, weak)}, nil, []string{Exercise, TreatLow}, Exercise},
		// The site's signals: the low and urgent low alarms before the carbs, and glucose now in range near the low
		{"a few carbs after an urgent low, back near the low", SignalsOf(v), []float64{45, 45, 45, 83}, []string{TreatLow, PreventLow}, TreatLow},
		{"a few carbs after a low, back near the low", SignalsOf(v), []float64{62, 62, 62, 83}, []string{TreatLow, PreventLow}, ""},
		{"a few carbs while steady in range", SignalsOf(v), []float64{120, 120, 120, 120}, []string{}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := sugarql.New(noon.Add(-6*time.Hour), noon.Add(2*time.Hour), time.UTC)
			s.Add(sugarql.Carbs, noon, 15)
			for i, value := range tt.glucose {
				s.Set(sugarql.GlucoseReading, noon.Add(time.Duration(5*(i+1-len(tt.glucose)))*time.Minute), value)
			}
			ranked, suggested, err := tt.signals.Rank(s, noon)
			require.NoError(t, err)
			require.Equal(t, tt.ranked, ranked)
			require.Equal(t, tt.suggested, suggested)
			// Suggest is the same pass
			got, err := tt.signals.Suggest(s, noon)
			require.NoError(t, err)
			require.Equal(t, tt.suggested, got)
		})
	}
}
