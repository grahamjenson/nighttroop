package alarms

import (
	"cmp"

	"nighttroop.t1d.nz/utils/settings"
)

// Every is each kind of alarm with the values the settings give it, turned on or not, in the order they are checked.
// The device battery alarm has the device the settings choose, or the first of the devices it was given when it
// checked a list of them, or none.
func Every(v settings.SettingsValues) []Alarm {
	on, glucose := v.Alarms, v.Range
	battery := on.DeviceBatteryLow
	return []Alarm{
		UrgentLowAlarm{Mgdl: float64(glucose.UrgentLowMgdl)},
		LowAlarm{Mgdl: float64(glucose.LowMgdl), Minutes: on.Low.Minutes},
		PredictedLowAlarm{Mgdl: float64(glucose.LowMgdl), Minutes: on.LowPrediction.Minutes},
		UrgentHighAlarm{Mgdl: float64(glucose.UrgentHighMgdl)},
		HighAlarm{Mgdl: float64(glucose.HighMgdl), Minutes: on.High.Minutes},
		FastRiseAlarm{Mgdl: float64(on.FastRise.Mgdl), Minutes: on.FastRise.Minutes},
		FastDropAlarm{Mgdl: float64(on.FastDrop.Mgdl), Minutes: on.FastDrop.Minutes},
		NoDataAlarm{Minutes: on.NoData.Minutes},
		DeviceBatteryAlarm{Percent: float64(battery.Percent), Minutes: battery.Minutes, Device: cmp.Or(battery.Device, cmp.Or(battery.Devices...))},
	}
}

// RepeatMs is the RepeatMs of the type's alarm, which no setting changes, or 0 for a type the code does not know
func (t Type) RepeatMs() int64 {
	for _, alarm := range Every(settings.SettingsValues{}) {
		if alarm.Type() == t {
			return alarm.RepeatMs()
		}
	}
	return 0
}

// TurnedOn is whether the settings turn a kind of alarm on
func TurnedOn(v settings.SettingsValues, kind Type) bool {
	on := v.Alarms
	return map[Type]bool{UrgentLow: on.UrgentLow.Enabled, Low: on.Low.Enabled, PredictedLow: on.LowPrediction.Enabled, UrgentHigh: on.UrgentHigh.Enabled,
		High: on.High.Enabled, FastRise: on.FastRise.Enabled, FastDrop: on.FastDrop.Enabled, NoData: on.NoData.Enabled, DeviceBattery: on.DeviceBatteryLow.Enabled}[kind]
}

// FromSettings is the alarms turned on in the settings in effect for an identity, in the order they are checked
func FromSettings(v settings.SettingsValues) []Alarm {
	var alarms []Alarm
	for _, alarm := range Every(v) {
		// With no device chosen there is nothing for the device battery alarm to check
		if battery, ok := alarm.(DeviceBatteryAlarm); TurnedOn(v, alarm.Type()) && !(ok && battery.Device == "") {
			alarms = append(alarms, alarm)
		}
	}
	return alarms
}

// Checked is what a check found for an identity, which the checker sends as an alarm event when it notifies or the
// identity's alerting alarms change
type Checked struct {
	IdentityID    int64
	Notifications []Notification
	Alerting      []Type
	// WasAlerting are those that were alerting before the check, as the checker last sent them
	WasAlerting []Type
}
