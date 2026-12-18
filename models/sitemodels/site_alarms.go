package sitemodels

// SiteAlarm is one of the signed in identity's alarms, as its machine is in the site DB (docs/alarms.md). Deleting it
// snoozes it.
type SiteAlarm struct {
	// ID is its kind, as urgent_low
	ID     string `json:"id"`
	Urgent bool   `json:"urgent"`
	// Active is whether its condition is met; one that is not is only kept while it is snoozed
	Active bool `json:"active"`
	// Alerting is false while it is snoozed, or quieted by a louder alarm
	Alerting bool `json:"alerting"`
	// SnoozedUntil is when its snooze ends in milliseconds, unset while it is not snoozed
	SnoozedUntil *int64 `json:"snoozed_until"`
	// ActiveSince is when it became active in milliseconds, unset while it is not active
	ActiveSince *int64 `json:"active_since"`
	// Threshold and Minutes are of the identity's settings of its rule, each unset for an alarm without one: the
	// glucose, or the change of glucose for a rise or a drop, in the settings' units, or a device's battery percent;
	// and the minutes it is for, or within
	Threshold *float64 `json:"threshold"`
	Minutes   *int64   `json:"minutes"`
}

// SnoozeAlarm is how long to snooze an alarm for, one of SnoozeMinutes
type SnoozeAlarm struct {
	Minutes int64 `json:"minutes"`
}

// SnoozeMinutes are the lengths a person can snooze an alarm for, the shortest first. An urgent alarm can be snoozed
// for at most UrgentSnoozeMinutes, so a low is not silenced for long.
var SnoozeMinutes = []int64{15, 30, 60, 120}

const UrgentSnoozeMinutes = 60
