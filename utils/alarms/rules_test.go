package alarms

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/utils/sugarql"
)

// every is each kind of alarm, with settings
var every = []Alarm{
	UrgentLowAlarm{Mgdl: 54}, LowAlarm{Mgdl: 70, Minutes: 15}, PredictedLowAlarm{Mgdl: 70, Minutes: 30},
	UrgentHighAlarm{Mgdl: 250}, HighAlarm{Mgdl: 180, Minutes: 30}, FastRiseAlarm{Mgdl: 30, Minutes: 15},
	FastDropAlarm{Mgdl: 30, Minutes: 15}, NoDataAlarm{Minutes: 20},
	DeviceBatteryAlarm{Percent: 20, Minutes: 30, Devices: []string{"phone"}},
}

// Each kind of alarm has its own rule, which is shown to a person as its string: the string reads back to the same
// rule, and the alarm gives a value to each variable the rule names and no other
func TestEachAlarmHasItsRule(t *testing.T) {
	require.Len(t, every, len(Types))
	for _, alarm := range every {
		t.Run(string(alarm.Type()), func(t *testing.T) {
			text := alarm.Rule().String()
			read, err := sugarql.Parse(text)
			require.NoError(t, err, text)
			require.Equal(t, alarm.Rule(), read)
			var given []string
			for name := range alarm.Vars() {
				given = append(given, name)
			}
			slices.Sort(given)
			require.Equal(t, sugarql.Variables(alarm.Rule()), given)
			for _, issue := range issuesOf(text, alarm.Vars()) {
				t.Errorf("%s: %s", text, issue.Message)
			}
		})
	}
}

// issuesOf are what is wrong with a rule as a person could have written it, of the catalog's metrics
func issuesOf(text string, vars sugarql.Vars) []sugarql.Issue {
	_, issues := sugarql.Validate(text, sugarql.Check{Metrics: sugarql.Catalog, Values: vars})
	return issues
}

// The alarms that are active for readings each 5 minutes, by their rules
func TestTheAlarmsThatAreActive(t *testing.T) {
	// The readings, the oldest first, each 5 minutes; 0 is a reading that did not come. Before is one more reading,
	// a minute before the newest. Now is after minutes after the newest.
	tests := []struct {
		name     string
		readings []float64
		before   float64
		after    int64
		active   []Type
	}{
		{"steady in range", []float64{100, 101, 100, 99, 100, 100, 101, 100}, 0, 1, nil},
		{"no readings", nil, 0, 0, nil},
		{"one reading under the urgent low", []float64{50}, 0, 1, []Type{UrgentLow}},
		{"just low", []float64{100, 100, 65}, 0, 1, []Type{PredictedLow, FastDrop}},
		{"low for 20 minutes", []float64{100, 90, 65, 64, 63, 62, 61}, 0, 1, []Type{Low, PredictedLow}},
		{"low for 20 minutes with a reading that did not come", []float64{100, 65, 64, 0, 63, 62}, 0, 1, []Type{Low, PredictedLow}},
		{"urgent low", []float64{80, 70, 60, 50}, 0, 1, []Type{UrgentLow, PredictedLow, FastDrop}},
		{"high for 35 minutes", []float64{190, 191, 190, 192, 190, 191, 190, 190}, 0, 1, []Type{High}},
		{"high for 10 minutes", []float64{150, 150, 190, 190, 190}, 0, 1, []Type{FastRise}},
		{"urgent high", []float64{240, 245, 250, 255, 260, 262, 263, 264}, 0, 1, []Type{UrgentHigh, High}},
		{"rising fast", []float64{100, 110, 125, 140}, 0, 1, []Type{FastRise}},
		{"falling fast to a low", []float64{140, 125, 110, 95}, 0, 1, []Type{PredictedLow, FastDrop}},
		{"falling slowly to a low", []float64{100, 96, 92, 88}, 0, 1, []Type{PredictedLow}},
		{"two readings a minute apart are not a trend", []float64{0, 0, 0, 100}, 110, 1, nil},
		{"no reading for 30 minutes", []float64{100, 100, 100}, 0, 30, []Type{NoData}},
		{"no reading for 20 minutes, to the millisecond", []float64{100, 100, 100}, 0, 20, []Type{NoData}},
		{"no reading for 10 minutes", []float64{100, 100, 100}, 0, 10, nil},
		{"low, then no reading for 30 minutes", []float64{65, 64, 63, 62}, 0, 30, []Type{Low, PredictedLow, NoData}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			newest := int64(1_000 * minute)
			var readings []Reading
			for i, mgdl := range tt.readings {
				if mgdl > 0 {
					readings = append(readings, Reading{At: newest - int64(len(tt.readings)-1-i)*5*minute, Mgdl: mgdl})
				}
			}
			if tt.before > 0 {
				readings = append(readings, Reading{At: newest - minute, Mgdl: tt.before})
			}
			active, err := actives(every, readings, newest+tt.after*minute)
			require.NoError(t, err)
			var got []Type
			for _, kind := range Types {
				if active[kind] {
					got = append(got, kind)
				}
			}
			require.Equal(t, tt.active, got)
		})
	}
}
