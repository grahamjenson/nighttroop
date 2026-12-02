package alarms

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDeviceBattery(t *testing.T) {
	now := int64(1_000 * minute)
	fresh, old := now-5*minute, now-30*minute
	battery := func(percent float64) *float64 { return &percent }
	tests := []struct {
		name     string
		statuses map[string]DeviceStatus
		active   bool
	}{
		{"a device that has never sent a status", nil, false},
		{"a fresh status over the percent", map[string]DeviceStatus{"phone": {At: fresh, BatteryPercent: battery(50)}}, false},
		{"a fresh status at the percent", map[string]DeviceStatus{"phone": {At: fresh, BatteryPercent: battery(20)}}, false},
		{"a fresh status under the percent", map[string]DeviceStatus{"phone": {At: fresh, BatteryPercent: battery(19)}}, true},
		{"under the percent while charging", map[string]DeviceStatus{"phone": {At: fresh, BatteryPercent: battery(5), Charging: true}}, false},
		{"a fresh status with no battery", map[string]DeviceStatus{"phone": {At: fresh}}, false},
		{"a status a minute short of its minutes", map[string]DeviceStatus{"phone": {At: old + minute, BatteryPercent: battery(90)}}, false},
		{"no status for 40 days", map[string]DeviceStatus{"phone": {At: now - 40*24*60*minute, BatteryPercent: battery(90)}}, true},
		{"a status from a clock that is ahead", map[string]DeviceStatus{"phone": {At: now + 2*minute, BatteryPercent: battery(10)}}, true},
		{"no status for its minutes", map[string]DeviceStatus{"phone": {At: old, BatteryPercent: battery(90)}}, true},
		{"no status for its minutes, charging when it was last heard from", map[string]DeviceStatus{"phone": {At: old, Charging: true}}, true},
		{"any one listed device", map[string]DeviceStatus{"phone": {At: fresh, BatteryPercent: battery(90)}, "pixel": {At: fresh, BatteryPercent: battery(10)}}, true},
		{"a device that is not listed", map[string]DeviceStatus{"other": {At: old, BatteryPercent: battery(1)}}, false},
	}
	for _, tt := range tests {
		alarm := DeviceBatteryAlarm{Percent: 20, Minutes: 30, Devices: []string{"phone", "pixel"}, Statuses: tt.statuses}
		active, err := actives([]Alarm{alarm}, nil, now)
		require.NoError(t, err)
		require.Equal(t, tt.active, active[DeviceBattery], tt.name)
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
		{"a percent over 100", DeviceBatteryAlarm{Percent: 120, Minutes: 30, Devices: []string{"phone"}, Statuses: map[string]DeviceStatus{"phone": {At: 1}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			now := int64(1_000 * minute)
			_, err := Check([]Alarm{tt.alarm}, State{}, []Reading{{At: now, Mgdl: 100}}, now)
			require.Error(t, err)
		})
	}
}
