package sitemodels

import "nighttroop.t1d.nz/utils/consts"

// Review is the site's recent doses and carbs a person gave that have no reserved reason, the newest first, to be
// given one (see utils/reasons)
type Review struct {
	Items []*ReviewItem `json:"items"`
	Units *consts.Units `json:"units"`
	// CanSave is whether the identity can give a record a reason, as one who can only read cannot
	CanSave bool `json:"can_save"`
}

// ReviewItem is a dose, carbs, a temp target or a profile switch with no reserved reason: what it was, what was known when it was given, the reason
// the site suggests for it, and the reasons a person can give it
type ReviewItem struct {
	// Kind is "insulin", "food", "temp_target" (an override is one) or "profile_switch", and ID its record's
	Kind       string `json:"kind"`
	ID         string `json:"id"`
	OccurredAt int64  `json:"occurred_at"`
	// Night is whether it was in the night, from midnight until 6 in the morning of the settings' timezone
	Night bool `json:"night"`
	// Units of insulin, for a dose, or Carbs in grams, for food
	Units *float64 `json:"units"`
	Carbs *float64 `json:"carbs"`
	// Name is the food's, or the profile's of a switch
	Name *string `json:"name"`
	// A temp target's targets, in the settings' units, and how long it or a profile switch is for. Multiplier is how
	// many times the profile's insulin an override or a switch gives, so 1.2 is 120%.
	LowTarget       *float64 `json:"low_target"`
	HighTarget      *float64 `json:"high_target"`
	DurationMinutes *int64   `json:"duration_minutes"`
	Multiplier      *float64 `json:"multiplier"`
	// Reason is what it has now: nil, or an app's or a person's own words
	Reason *string `json:"reason"`
	// Reading is the glucose when it was given, in the settings' units, and Falling whether it was going down fast.
	// IOB and COB are the loop's then. Each is nil with none near it.
	Reading *float64 `json:"reading"`
	Falling bool     `json:"falling"`
	Rising  bool     `json:"rising"`
	IOB     *float64 `json:"iob"`
	COB     *float64 `json:"cob"`
	// Intervention is "low" or "high" on the Interventions report: which it was against. Previous is the same of the
	// intervention before it, PreviousMinutes earlier, when that is 6 hours or less, as the dose that led to a low.
	Intervention    *string `json:"intervention"`
	Previous        *string `json:"previous"`
	PreviousMinutes *int64  `json:"previous_minutes"`
	// MealMinutes is how long before it the newest meal of the MealBefore before it was, on the Interventions report,
	// nil with none. Profile is what the profiles had in force when it was given.
	MealMinutes *int64       `json:"meal_minutes"`
	Profile     *ProfileThen `json:"profile"`
	// Suggested is the reserved reason the site suggests, nil when it cannot say, and Reasons those it can be given.
	// Likely are those of Reasons the signals say it is likely of, the most likely first: Suggested, when there is
	// one, is its first. A temp target, an override and a profile switch have none.
	Suggested *string  `json:"suggested"`
	Likely    []string `json:"likely"`
	Reasons   []string `json:"reasons"`
}

// ReviewReason is the reserved reason a person gives a record of the Review page
type ReviewReason struct {
	Reason string `json:"reason"`
}

// Interventions is the report of the interventions of the last days: the carbs, insulin, temp targets, overrides and
// profile switches a person gave against a low or a high, to see when in the day they are and what led to each
type Interventions struct {
	// Period is day, week, fortnight or month, from Start until End, in ms, as the AGP report's
	Period string        `json:"period"`
	Start  int64         `json:"start"`
	End    int64         `json:"end"`
	Units  *consts.Units `json:"units"`
	// TimeInRange is the percent of the period's glucose in range, nil with none
	TimeInRange *float64 `json:"time_in_range"`
	// Low and High are how many interventions were against each, and Unsorted how many records have no reason yet,
	// so are not counted
	Low      int64 `json:"low"`
	High     int64 `json:"high"`
	Unsorted int64 `json:"unsorted"`
	// Alarms are how many alarms of the identity that reads it started, and Snoozes how many times it snoozed one
	// (db.AlarmTransitions, db.SnoozeTransitions): each is one more thing to do, so they are counted beside the interventions
	Alarms  int64 `json:"alarms"`
	Snoozes int64 `json:"snoozes"`
	// Days are each of the days to today, the oldest first, and Hours each hour of the day, in the site's timezone
	Days  []*InterventionDay  `json:"days"`
	Hours []*InterventionHour `json:"hours"`
	// Places are the hours of the day where interventions against one side came back, on more than one day, the most
	// days first (see PlacesOf)
	Places []*InterventionPlace `json:"places"`
	// Items are the interventions, the newest first
	Items []*ReviewItem `json:"items"`
}

// InterventionDay is a day's time in range, a percent, nil with no readings, beside its interventions, alarms and
// snoozes
type InterventionDay struct {
	Date        string   `json:"date"`
	TimeInRange *float64 `json:"time_in_range"`
	Low         int64    `json:"low"`
	High        int64    `json:"high"`
	Alarms      int64    `json:"alarms"`
	Snoozes     int64    `json:"snoozes"`
}

// InterventionHour is the interventions, alarms and snoozes of all the days that were in one hour of the day, 0 to
// 23, and what the profiles had in force at its start on the period's last day, nil with none
type InterventionHour struct {
	Hour    int64        `json:"hour"`
	Low     int64        `json:"low"`
	High    int64        `json:"high"`
	Alarms  int64        `json:"alarms"`
	Snoozes int64        `json:"snoozes"`
	Profile *ProfileThen `json:"profile"`
}
