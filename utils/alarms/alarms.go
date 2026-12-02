// Package alarms decides, from a person's alarms and recent glucose readings, which alarms are active, which are
// alerting, and when to notify about them. Whether an alarm is active is the alarm's SugarQL rule, asked
// of the readings. It does no I/O: its caller gives it the readings, the time and the state it returned last, keeps
// the new state and sends the notifications.
package alarms

import (
	"maps"
	"time"

	"nighttroop.t1d.nz/utils/sugarql"
)

// Alarm is one of a person's alarms with its settings, each kind its own struct, as LowAlarm
type Alarm interface {
	// Type names the kind of alarm, as low
	Type() Type
	// RepeatMs is how long it waits, while it stays alerting, to notify again
	RepeatMs() int64
	// QuietedBy is the louder alarm that says all this one would, so this one does not alert while that one is
	// active, or "" when there is none
	QuietedBy() Type
	// Rule is its condition, a SugarQL rule: the alarm is active while it is true. Its String is the rule to show a
	// person. A rule of glucose is asked at the newest reading, and the others at now.
	Rule() sugarql.Query
	// Vars are its settings, as the variables of its rule
	Vars() sugarql.Vars
}

// Type names a kind of alarm
type Type string

const (
	UrgentLow  Type = "urgent_low"
	Low        Type = "low"
	UrgentHigh Type = "urgent_high"
	High       Type = "high"
	FastRise   Type = "fast_rise"
	FastDrop   Type = "fast_drop"
	NoData     Type = "no_data"
	// DeviceBattery is a listed device's battery being low, or the device not reporting
	DeviceBattery Type = "device_battery"
	// PredictedLow is glucose heading under the low alarm's, at its current trend
	PredictedLow Type = "predicted_low"
)

// Types are every kind of alarm, each louder one before the one it quiets, the order results list them in
var Types = []Type{UrgentLow, Low, PredictedLow, UrgentHigh, High, FastRise, FastDrop, NoData, DeviceBattery}

// Level is how urgent an alarm is, numbered as Nightscout's are
type Level int

const (
	Warn   Level = 1
	Urgent Level = 2
)

// Level is Urgent for the urgent low and high, and Warn for the others
func (t Type) Level() Level {
	if t == UrgentLow || t == UrgentHigh {
		return Urgent
	}
	return Warn
}

const minute = int64(60_000)

// UrgentLowAlarm is active while the newest reading is under Mgdl, and alerts every 5 minutes
type UrgentLowAlarm struct{ Mgdl float64 }

func (UrgentLowAlarm) Type() Type      { return UrgentLow }
func (UrgentLowAlarm) RepeatMs() int64 { return 5 * minute }
func (UrgentLowAlarm) QuietedBy() Type { return "" }

var urgentLowRule = sugarql.MustParse("last_over_time(glucose) < $urgent_low")

func (UrgentLowAlarm) Rule() sugarql.Query  { return urgentLowRule }
func (a UrgentLowAlarm) Vars() sugarql.Vars { return sugarql.Vars{"urgent_low": a.Mgdl} }

// LowAlarm is active once readings have been under Mgdl for Minutes, alerts every 15 minutes, and is quiet while the
// urgent low is active
type LowAlarm struct {
	Mgdl    float64
	Minutes int64
}

func (LowAlarm) Type() Type      { return Low }
func (LowAlarm) RepeatMs() int64 { return 15 * minute }
func (LowAlarm) QuietedBy() Type { return UrgentLow }

var lowRule = sugarql.MustParse("glucose < $low for $low_minutes")

func (LowAlarm) Rule() sugarql.Query { return lowRule }
func (a LowAlarm) Vars() sugarql.Vars {
	return sugarql.Vars{"low": a.Mgdl, "low_minutes": float64(a.Minutes)}
}

// PredictedLowAlarm is active while glucose is falling and, going on at its current trend for Minutes, would be under
// Mgdl, the low alarm's. The trend is its change over the newest readings within 15 minutes, which must span at least
// 5. It alerts every 15 minutes and is quiet once the low is active.
type PredictedLowAlarm struct {
	Mgdl    float64
	Minutes int64
}

func (PredictedLowAlarm) Type() Type      { return PredictedLow }
func (PredictedLowAlarm) RepeatMs() int64 { return 15 * minute }
func (PredictedLowAlarm) QuietedBy() Type { return Low }

// The readings a trend is of are 5 minutes apart or more, so two close together do not make a steep one.
var predictedLowRule = sugarql.MustParse("delta(glucose[15m]) < 0 and count_over_time(glucose_reading[10m] offset 5m) > 0 and extrapolate(glucose[15m], $predict_minutes) < $low")

func (PredictedLowAlarm) Rule() sugarql.Query { return predictedLowRule }
func (a PredictedLowAlarm) Vars() sugarql.Vars {
	return sugarql.Vars{"low": a.Mgdl, "predict_minutes": float64(a.Minutes)}
}

// UrgentHighAlarm is active while the newest reading is over Mgdl, and alerts every 5 minutes
type UrgentHighAlarm struct{ Mgdl float64 }

func (UrgentHighAlarm) Type() Type      { return UrgentHigh }
func (UrgentHighAlarm) RepeatMs() int64 { return 5 * minute }
func (UrgentHighAlarm) QuietedBy() Type { return "" }

var urgentHighRule = sugarql.MustParse("last_over_time(glucose) > $urgent_high")

func (UrgentHighAlarm) Rule() sugarql.Query  { return urgentHighRule }
func (a UrgentHighAlarm) Vars() sugarql.Vars { return sugarql.Vars{"urgent_high": a.Mgdl} }

// HighAlarm is active once readings have been over Mgdl for Minutes, alerts every 15 minutes, and is quiet while the
// urgent high is active
type HighAlarm struct {
	Mgdl    float64
	Minutes int64
}

func (HighAlarm) Type() Type      { return High }
func (HighAlarm) RepeatMs() int64 { return 15 * minute }
func (HighAlarm) QuietedBy() Type { return UrgentHigh }

var highRule = sugarql.MustParse("glucose > $high for $high_minutes")

func (HighAlarm) Rule() sugarql.Query { return highRule }
func (a HighAlarm) Vars() sugarql.Vars {
	return sugarql.Vars{"high": a.Mgdl, "high_minutes": float64(a.Minutes)}
}

// FastRiseAlarm is active once glucose has risen by Mgdl or more over the newest readings within Minutes, and alerts
// every 15 minutes
type FastRiseAlarm struct {
	Mgdl    float64
	Minutes int64
}

func (FastRiseAlarm) Type() Type      { return FastRise }
func (FastRiseAlarm) RepeatMs() int64 { return 15 * minute }
func (FastRiseAlarm) QuietedBy() Type { return "" }

var fastRiseRule = sugarql.MustParse("delta(glucose[$rise_minutes]) >= $rise")

func (FastRiseAlarm) Rule() sugarql.Query { return fastRiseRule }
func (a FastRiseAlarm) Vars() sugarql.Vars {
	return sugarql.Vars{"rise": a.Mgdl, "rise_minutes": float64(a.Minutes)}
}

// FastDropAlarm is active once glucose has fallen by Mgdl or more over the newest readings within Minutes, and alerts
// every 15 minutes
type FastDropAlarm struct {
	Mgdl    float64
	Minutes int64
}

func (FastDropAlarm) Type() Type      { return FastDrop }
func (FastDropAlarm) RepeatMs() int64 { return 15 * minute }
func (FastDropAlarm) QuietedBy() Type { return "" }

var fastDropRule = sugarql.MustParse("delta(glucose[$drop_minutes]) <= -$drop")

func (FastDropAlarm) Rule() sugarql.Query { return fastDropRule }
func (a FastDropAlarm) Vars() sugarql.Vars {
	return sugarql.Vars{"drop": a.Mgdl, "drop_minutes": float64(a.Minutes)}
}

// NoDataAlarm is active once there has been no reading for Minutes, after at least one, and alerts every 15 minutes
type NoDataAlarm struct{ Minutes int64 }

func (NoDataAlarm) Type() Type      { return NoData }
func (NoDataAlarm) RepeatMs() int64 { return 15 * minute }
func (NoDataAlarm) QuietedBy() Type { return "" }

var noDataRule = sugarql.MustParse("count_over_time(glucose_reading) > 0 and no glucose_reading for $no_data_minutes")

func (NoDataAlarm) Rule() sugarql.Query  { return noDataRule }
func (a NoDataAlarm) Vars() sugarql.Vars { return sugarql.Vars{"no_data_minutes": float64(a.Minutes)} }

// DeviceBatteryAlarm is active while any of its Devices, by its newest status, is under Percent battery and not
// charging, or has sent no status for Minutes. A device that has never sent one is not alarmed for, as no data is
// not. It alerts every 30 minutes.
type DeviceBatteryAlarm struct {
	Percent float64
	Minutes int64
	Devices []string
	// Statuses are the newest status of each of its devices that has sent one, which its checker gives it
	Statuses map[string]DeviceStatus
}

// DeviceStatus is what a device last said of itself, at a time in milliseconds
type DeviceStatus struct {
	At             int64
	BatteryPercent *float64
	Charging       bool
}

func (DeviceBatteryAlarm) Type() Type      { return DeviceBattery }
func (DeviceBatteryAlarm) RepeatMs() int64 { return 30 * minute }
func (DeviceBatteryAlarm) QuietedBy() Type { return "" }

// It is asked of each of its devices: the metrics of a device have the label device.
var deviceBatteryRule = sugarql.MustParse("(last_over_time(battery) < $percent and not last_over_time(charging) = 1) or (count_over_time(device_status) > 0 and no device_status for $battery_minutes)")

func (DeviceBatteryAlarm) Rule() sugarql.Query { return deviceBatteryRule }
func (a DeviceBatteryAlarm) Vars() sugarql.Vars {
	return sugarql.Vars{"percent": a.Percent, "battery_minutes": float64(a.Minutes)}
}

// schema is the catalog's metrics with glucose the newest reading however old it is: an alarm of glucose is
// measured by readings, not the time now, so a check without a new reading cannot make one last
var schema = func() sugarql.Schema {
	schema := maps.Clone(sugarql.Catalog)
	schema[sugarql.Glucose] = sugarql.Def{Kind: sugarql.State, Type: "glucose", Of: sugarql.GlucoseReading, Hold: sugarql.MaxRange}
	return schema
}()

// actives are the types of the alarms whose rules are true at now, of the readings and of the statuses of the
// devices a battery alarm checks. An alarm of glucose is asked at the newest reading, and the others at now, or at
// the newest reading or status if a clock that is ahead put one after now.
func actives(alarms []Alarm, readings []Reading, now int64) (map[Type]bool, error) {
	end, newest := now, int64(0)
	for _, reading := range readings {
		end, newest = max(end, reading.At), max(newest, reading.At)
	}
	for _, alarm := range alarms {
		if battery, ok := alarm.(DeviceBatteryAlarm); ok {
			for _, device := range battery.Devices {
				end = max(end, battery.Statuses[device].At)
			}
		}
	}
	s := sugarql.New(time.UnixMilli(end).Add(-sugarql.MaxRange), time.UnixMilli(end), time.UTC)
	s.Schema = schema
	for _, reading := range readings {
		s.Add(sugarql.GlucoseReading, time.UnixMilli(reading.At), reading.Mgdl)
	}
	active := map[Type]bool{}
	for _, alarm := range alarms {
		of, at := []*sugarql.Series{s}, time.UnixMilli(end)
		switch alarm := alarm.(type) {
		case NoDataAlarm:
		case DeviceBatteryAlarm:
			of = nil
			for _, device := range alarm.Devices {
				status, ok := alarm.Statuses[device]
				if !ok {
					continue
				}
				// A status from before the series is at its start: the device has still not reported since
				when := time.UnixMilli(max(status.At, s.From().UnixMilli()))
				s.Add(sugarql.DeviceStatus, when, 1, "device", device)
				if status.BatteryPercent != nil {
					s.Set(sugarql.Battery, when, *status.BatteryPercent, "device", device)
				}
				charging := map[bool]float64{true: 1}[status.Charging]
				s.Set(sugarql.Charging, when, charging, "device", device)
				of = append(of, s.With("device", device))
			}
		default:
			if at = time.UnixMilli(newest); len(readings) == 0 {
				of = nil
			}
		}
		for _, series := range of {
			is, err := series.At(alarm.Rule(), at, alarm.Vars())
			if err != nil {
				return nil, err
			}
			active[alarm.Type()] = active[alarm.Type()] || is
		}
	}
	return active, nil
}

// Reading is a glucose reading in mg/dL at a time in milliseconds
type Reading struct {
	At   int64
	Mgdl float64
}

// AlarmState is one kind of alarm's state between checks, all times in milliseconds
type AlarmState struct {
	// ActiveSince is when the alarm became active, or 0 while it is not
	ActiveSince int64
	// NotifiedAt is when it last notified. It is kept after the alarm stops being active, so one that stops and
	// starts again is not notified sooner than it would have been had it stayed active.
	NotifiedAt int64
	// SnoozedUntil is when its snooze ends; until then it does not alert, even if it stops and starts again
	SnoozedUntil int64
}

// State is each kind of alarm's state, which a check returns for the caller to give the next one
type State map[Type]AlarmState

// Kind is what a notification says about its alarm
type Kind string

const (
	Started  Kind = "started"
	Repeated Kind = "repeated"
	Cleared  Kind = "cleared"
)

// Notification is news of an alarm to send
type Notification struct {
	Type Type
	Kind Kind
	At   int64
}

// Result is what a check found
type Result struct {
	// State is for the caller to give the next check
	State State
	// Active are the alarms whose condition is met, alerting or not
	Active []Alarm
	// Alerting are the active alarms that are not snoozed or quieted by a louder one, which should be heard
	Alerting []Alarm
	// Notifications are the news to send now: an alerting alarm starts, then repeats while it stays alerting, then
	// clears when it stops being active, if it notified since it became active
	Notifications []Notification
}

// Check is the alarms at now, from the alarms turned on, the last check's state, and the recent readings, which must
// include the newest if there is any. It is called for each new reading, and periodically, so an alarm that waits on
// time, like no data or a repeat, notifies without a new reading. It is an error if an alarm's settings are not
// values its rule can have.
func Check(alarms []Alarm, state State, readings []Reading, now int64) (Result, error) {
	turnedOn := map[Type]Alarm{}
	for _, alarm := range alarms {
		turnedOn[alarm.Type()] = alarm
	}
	active, err := actives(alarms, readings, now)
	if err != nil {
		return Result{}, err
	}

	result := Result{State: State{}}
	for _, t := range Types {
		alarm, s := turnedOn[t], state[t]
		notifiedSinceActive := s.ActiveSince != 0 && s.NotifiedAt >= s.ActiveSince
		if !active[t] {
			if notifiedSinceActive {
				result.Notifications = append(result.Notifications, Notification{Type: t, Kind: Cleared, At: now})
			}
			s.ActiveSince = 0
		} else {
			if s.ActiveSince == 0 {
				s.ActiveSince = now
			}
			result.Active = append(result.Active, alarm)
			if now >= s.SnoozedUntil && !active[alarm.QuietedBy()] {
				result.Alerting = append(result.Alerting, alarm)
				if now-s.NotifiedAt >= alarm.RepeatMs() {
					kind := Started
					if notifiedSinceActive {
						kind = Repeated
					}
					result.Notifications = append(result.Notifications, Notification{Type: t, Kind: kind, At: now})
					s.NotifiedAt = now
				}
			}
		}
		// An alarm that is not active, and whose last notification and snooze no longer matter, is forgotten
		if s.ActiveSince != 0 || now < s.SnoozedUntil || (alarm != nil && now-s.NotifiedAt < alarm.RepeatMs()) {
			result.State[t] = s
		}
	}
	return result, nil
}
