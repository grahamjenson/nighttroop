package alarms

import (
	"testing"
	"time"

	"github.com/grahamjenson/nighttroop/modules/sugarql"
	"github.com/stretchr/testify/require"
)

// status is what a device said of itself at a time: its battery, if it said, and whether it charges
type status struct {
	At             int64
	BatteryPercent *float64
	Charging       bool
}

func TestDeviceBattery(t *testing.T) {
	now := int64(1_000 * minute)
	fresh, old := now-5*minute, now-30*minute
	battery := func(percent float64) *float64 { return &percent }
	tests := []struct {
		name     string
		statuses map[string][]status
		active   bool
	}{
		{"a device that has never sent a status", nil, false},
		{"a fresh status over the percent", map[string][]status{"phone": {{At: fresh, BatteryPercent: battery(50)}}}, false},
		{"a fresh status at the percent", map[string][]status{"phone": {{At: fresh, BatteryPercent: battery(20)}}}, false},
		{"a fresh status under the percent", map[string][]status{"phone": {{At: fresh, BatteryPercent: battery(19)}}}, true},
		{"under the percent while charging", map[string][]status{"phone": {{At: fresh, BatteryPercent: battery(5), Charging: true}}}, false},
		{"a fresh status with no battery", map[string][]status{"phone": {{At: fresh}}}, false},
		{"the newest battery it said, with a newer status that said none", map[string][]status{"phone": {{At: old, BatteryPercent: battery(10)}, {At: fresh}}}, true},
		{"a status a minute short of its minutes", map[string][]status{"phone": {{At: old + minute, BatteryPercent: battery(90)}}}, false},
		{"a status from a clock that is ahead", map[string][]status{"phone": {{At: now + 2*minute, BatteryPercent: battery(10)}}}, true},
		{"no status for its minutes", map[string][]status{"phone": {{At: old, BatteryPercent: battery(90)}}}, true},
		{"no status for its minutes, charging when it was last heard from", map[string][]status{"phone": {{At: old, Charging: true}}}, true},
		{"another device that is low", map[string][]status{"phone": {{At: fresh, BatteryPercent: battery(90)}}, "pixel": {{At: fresh, BatteryPercent: battery(10)}}}, false},
		{"a low phone that charges and another device that does not", map[string][]status{"phone": {{At: fresh, BatteryPercent: battery(10), Charging: true}}, "pixel": {{At: fresh, BatteryPercent: battery(90)}}}, false},
		{"a low phone that does not charge and another device that does", map[string][]status{"phone": {{At: fresh, BatteryPercent: battery(10)}}, "pixel": {{At: fresh, BatteryPercent: battery(90), Charging: true}}}, true},
		{"only another device, which went quiet", map[string][]status{"other": {{At: old, BatteryPercent: battery(1)}}}, false},
	}
	for _, tt := range tests {
		s := seriesOf(now, nil)
		for device, statuses := range tt.statuses {
			for _, status := range statuses {
				at := time.UnixMilli(min(status.At, now)) // as a site's series has it
				s.Add(sugarql.DeviceStatus, at, 1, "device", device)
				if status.BatteryPercent != nil {
					s.Set(sugarql.Battery, at, *status.BatteryPercent, "device", device)
				}
				s.Set(sugarql.Charging, at, map[bool]float64{true: 1}[status.Charging], "device", device)
			}
		}
		active, err := IsActive(DeviceBatteryAlarm{Percent: 20, Minutes: 30, Device: "phone"}, s, now)
		require.NoError(t, err)
		require.Equal(t, tt.active, active, tt.name)
	}
}

// A check is an error, not a quiet alarm, when an alarm's settings are not values its rule can have
func TestCheckRefusesSettingsItsRuleCannotHave(t *testing.T) {
	tests := []struct {
		name  string
		alarm Alarm
	}{
		{"a low that is not a glucose", LowAlarm{Mgdl: 5, Minutes: 15}},
		{"minutes that are less than none", HighAlarm{Mgdl: 180, Minutes: -5}},
		{"a percent over 100", DeviceBatteryAlarm{Percent: 120, Minutes: 30, Device: "phone"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			now := int64(1_000 * minute)
			_, err := check([]Alarm{tt.alarm}, Machines{}, seriesOf(now, []Reading{{At: now, Mgdl: 100}}), now)
			require.Error(t, err)
		})
	}
}
