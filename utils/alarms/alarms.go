// Package alarms is the alarms of a person and their state machines (docs/alarms.md). Whether an alarm is active is
// the alarm's SugarQL rule, asked of the site's series (Rules). Each alarm and each snooze of a person is a machine,
// and Step moves them from their states to the next. It does no I/O: its caller reads the machines, gives them to
// Step with the rules, writes the transitions it returns, and starts their side effects.
package alarms

import (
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
	// Rule is its condition, a SugarQL rule: the alarm is active while it is true of the site's series. Its String
	// is the rule to show a person. Asked over history (Series.Periods), it is when the alarm was active.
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

var urgentLowRule = sugarql.MustParse("last(glucose) < $urgent_low")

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

var lowRule = sugarql.MustParse("glucose < $low and no glucose_reading >= $low for $low_minutes")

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
var predictedLowRule = sugarql.MustParse("(delta(glucose[15m]) < 0 and count(glucose_reading[10m] offset 5m) > 0 and extrapolate(glucose[15m], $predict_minutes) < $low) at last glucose_reading")

func (PredictedLowAlarm) Rule() sugarql.Query { return predictedLowRule }
func (a PredictedLowAlarm) Vars() sugarql.Vars {
	return sugarql.Vars{"low": a.Mgdl, "predict_minutes": float64(a.Minutes)}
}

// UrgentHighAlarm is active while the newest reading is over Mgdl, and alerts every 5 minutes
type UrgentHighAlarm struct{ Mgdl float64 }

func (UrgentHighAlarm) Type() Type      { return UrgentHigh }
func (UrgentHighAlarm) RepeatMs() int64 { return 5 * minute }
func (UrgentHighAlarm) QuietedBy() Type { return "" }

var urgentHighRule = sugarql.MustParse("last(glucose) > $urgent_high")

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

var highRule = sugarql.MustParse("glucose > $high and no glucose_reading <= $high for $high_minutes")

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

var fastRiseRule = sugarql.MustParse("delta(glucose[$rise_minutes]) >= $rise at last glucose_reading")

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

var fastDropRule = sugarql.MustParse("delta(glucose[$drop_minutes]) <= -$drop at last glucose_reading")

func (FastDropAlarm) Rule() sugarql.Query { return fastDropRule }
func (a FastDropAlarm) Vars() sugarql.Vars {
	return sugarql.Vars{"drop": a.Mgdl, "drop_minutes": float64(a.Minutes)}
}

// NoDataAlarm is active once there has been no reading for Minutes, after at least one, and alerts every 15 minutes
type NoDataAlarm struct{ Minutes int64 }

func (NoDataAlarm) Type() Type      { return NoData }
func (NoDataAlarm) RepeatMs() int64 { return 15 * minute }
func (NoDataAlarm) QuietedBy() Type { return "" }

var noDataRule = sugarql.MustParse("count(glucose_reading) > 0 and no glucose_reading for $no_data_minutes")

func (NoDataAlarm) Rule() sugarql.Query  { return noDataRule }
func (a NoDataAlarm) Vars() sugarql.Vars { return sugarql.Vars{"no_data_minutes": float64(a.Minutes)} }

// DeviceBatteryAlarm is active while its Device is under Percent battery and not charging, by the newest it said of
// each, or has sent no status for Minutes. A device that has never sent one is not alarmed for, as no data is not.
// It alerts every 30 minutes.
type DeviceBatteryAlarm struct {
	Percent float64
	Minutes int64
	// Device is the name the device gives its statuses, which its person chooses: the phone of the person with
	// diabetes
	Device string
}

func (DeviceBatteryAlarm) Type() Type      { return DeviceBattery }
func (DeviceBatteryAlarm) RepeatMs() int64 { return 30 * minute }
func (DeviceBatteryAlarm) QuietedBy() Type { return "" }

var deviceBatteryRule = sugarql.MustParse("(last(battery{device=$device}) < $percent and not last(charging{device=$device}) = 1) or " +
	"(count(device_status{device=$device}) > 0 and no device_status{device=$device} for $battery_minutes)")

func (DeviceBatteryAlarm) Rule() sugarql.Query { return deviceBatteryRule }
func (a DeviceBatteryAlarm) Vars() sugarql.Vars {
	return sugarql.Vars{"percent": a.Percent, "battery_minutes": float64(a.Minutes), "device": a.Device}
}

// IsActive is whether an alarm's rule is true of a site's series at now
func IsActive(alarm Alarm, s *sugarql.Series, now int64) (bool, error) {
	return s.At(alarm.Rule(), time.UnixMilli(now), alarm.Vars())
}

// MaxSnooze is the longest an alarm is snoozed for, so one cannot silence an alarm for good
const MaxSnooze = 24 * time.Hour

// Kind is what a notification says about its alarm
type Kind string

const (
	Started  Kind = "started"
	Repeated Kind = "repeated"
	Cleared  Kind = "cleared"
)

// Notification is news of an alarm to send, a side effect of a transition of its machine (Step)
type Notification struct {
	Type Type
	Kind Kind
	At   int64
}

// Rules are whether each alarm's rule is true of a site's series at now, by type. It is an error if an alarm's
// settings are not values its rule can have.
func Rules(alarms []Alarm, s *sugarql.Series, now int64) (map[Type]bool, error) {
	active := map[Type]bool{}
	for _, alarm := range alarms {
		is, err := IsActive(alarm, s, now)
		if err != nil {
			return nil, err
		}
		active[alarm.Type()] = is
	}
	return active, nil
}

// QuietPeriods are, for each period an alarm was active, the parts of it the alarm was quiet for by Step's rule: while
// its QuietedBy, turned on, was active too. Active are the periods of each alarm turned on, the oldest first, as
// Series.Periods gives them for its rule. A snooze is not in them: it is not of the series.
func QuietPeriods(alarm Alarm, active map[Type][]sugarql.Period) [][]sugarql.Period {
	own, louder := active[alarm.Type()], active[alarm.QuietedBy()]
	quiet, first := make([][]sugarql.Period, len(own)), 0
	for n, period := range own {
		for first < len(louder) && !louder[first].To.After(period.From) {
			first++
		}
		for _, l := range louder[first:] {
			if !l.From.Before(period.To) {
				break
			}
			part := sugarql.Period{From: l.From, To: l.To}
			if part.From.Before(period.From) {
				part.From = period.From
			}
			if part.To.After(period.To) {
				part.To = period.To
			}
			quiet[n] = append(quiet[n], part)
		}
	}
	return quiet
}
