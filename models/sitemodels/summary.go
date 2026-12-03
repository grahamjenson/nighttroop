package sitemodels

import "nighttroop.t1d.nz/utils/consts"

// Summary is what happened on the site in the last Hours, each list newest first
type Summary struct {
	Hours int64 `json:"hours"`
	// Since is when the summary starts, in milliseconds
	Since int64         `json:"since"`
	Units *consts.Units `json:"units"`
	// RangeLow and RangeHigh are the range settings' low and high, in Units: a reading below or above is out of range
	RangeLow  float64 `json:"range_low"`
	RangeHigh float64 `json:"range_high"`
	// RangeUrgentLow and RangeUrgentHigh are the range settings' urgent low and high, in Units
	RangeUrgentLow  float64 `json:"range_urgent_low"`
	RangeUrgentHigh float64 `json:"range_urgent_high"`

	// CurrentGlucose is the newest CGM reading from Since, its change since the CGM reading before it. A finger stick
	// is only in GlucoseReadings, unless there is no CGM reading from Since. It is null with no reading.
	CurrentGlucose *SiteCleanGlucoseReading `json:"current_glucose"`

	// GlucoseReadings are cleaned, the same glucose from more than one source kept once
	GlucoseReadings []*SiteCleanGlucoseReading `json:"glucose_readings"`
	InsulinDoses    []*SiteInsulinDose         `json:"insulin_doses"`
	FoodIntakes     []*SiteFoodIntake          `json:"food_intakes"`
	TempTargets     []*SiteTempTarget          `json:"temp_targets"`
	TempBasals      []*SiteTempBasal           `json:"temp_basals"`

	// DeviceStatuses is each device's latest status
	DeviceStatuses []*SiteDeviceStatus `json:"device_statuses"`
	// Loop is the latest status from the PWD's phone with loop information, for its IOB and COB
	Loop *SiteDeviceStatus `json:"loop"`

	// Alarms are the identity's active alarms, and those it has snoozed that are not, the most urgent first
	Alarms []*SiteAlarm `json:"alarms"`
	// AlarmPeriods are when the condition of each kind of alarm was true from Since, with the identity's settings as
	// they are now, turned on or not, in the order alarms are checked. A kind with no period is not in it.
	AlarmPeriods []SummaryAlarmPeriods `json:"alarm_periods"`

	// Minutes are the targets and basal in force each minute from Since, the first at Since and each a minute after
	Minutes []SummaryMinute `json:"minutes"`

	// Today is the day so far from midnight in the settings' timezone, and Yesterday the whole day before it
	Today     SummaryDay `json:"today"`
	Yesterday SummaryDay `json:"yesterday"`
	// LastWeek, LastFortnight and LastMonth are the mean day of the last whole week, fortnight and month before
	// today's, from the settings' week start day, their time in range and total daily dose the means of their days with
	// data
	LastWeek      SummaryDay `json:"last_week"`
	LastFortnight SummaryDay `json:"last_fortnight"`
	LastMonth     SummaryDay `json:"last_month"`
	// SensorStartedAt is when the latest CGM sensor was started or changed, and SiteChangedAt when the pump site was
	// last changed, in milliseconds, null when there is none
	SensorStartedAt *int64 `json:"sensor_started_at"`
	SiteChangedAt   *int64 `json:"site_changed_at"`
}

// SummaryAlarmPeriods are the times one kind of alarm's condition was true, the oldest first. A snooze and a repeat
// change what was heard, not these: a period says the parts of it that were snoozed.
type SummaryAlarmPeriods struct {
	// Type is its kind, as urgent_low
	Type   string `json:"type"`
	Urgent bool   `json:"urgent"`
	// Enabled is whether the alarm is turned on: when it is not, the periods are when it would have been active
	Enabled bool                 `json:"enabled"`
	Periods []SummaryAlarmPeriod `json:"periods"`
}

// SummaryAlarmPeriod is the time, in milliseconds, an alarm's condition was true from and until
type SummaryAlarmPeriod struct {
	From int64 `json:"from"`
	To   int64 `json:"to"`
	// Quiet are the parts of it the alarm did not sound for, the oldest first, as a louder alarm that quiets it was
	// active then too. An alarm that is off has none.
	Quiet []SummaryAlarmQuiet `json:"quiet"`
	// Snoozed are the parts of it the identity had the alarm snoozed for, the oldest first, from the alarm events
	// recorded as it snoozed it: each from when it snoozed it until the snooze or the period ended
	Snoozed []SummaryAlarmSnooze `json:"snoozed"`
}

// SummaryAlarmSnooze is a time, in milliseconds, an alarm was snoozed from and until
type SummaryAlarmSnooze struct {
	From int64 `json:"from"`
	To   int64 `json:"to"`
}

// SummaryAlarmQuiet is a time, in milliseconds, an alarm was quiet from and until, and By the kind of the louder alarm
// that made it quiet, as urgent_low
type SummaryAlarmQuiet struct {
	From int64  `json:"from"`
	To   int64  `json:"to"`
	By   string `json:"by"`
}
