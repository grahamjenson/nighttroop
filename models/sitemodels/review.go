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

// ReviewItem is a dose or carbs with no reserved reason: what it was, what was known when it was given, the reason
// the site suggests for it, and the reasons a person can give it
type ReviewItem struct {
	// Kind is "insulin" or "food", and ID its record's
	Kind       string `json:"kind"`
	ID         string `json:"id"`
	OccurredAt int64  `json:"occurred_at"`
	// Units of insulin, for a dose, or Carbs in grams, for food
	Units *float64 `json:"units"`
	Carbs *float64 `json:"carbs"`
	Name  *string  `json:"name"`
	// Reason is what it has now: nil, or an app's or a person's own words
	Reason *string `json:"reason"`
	// Reading is the glucose when it was given, in the settings' units, and Falling whether it was going down fast.
	// IOB and COB are the loop's then. Each is nil with none near it.
	Reading *float64 `json:"reading"`
	Falling bool     `json:"falling"`
	IOB     *float64 `json:"iob"`
	COB     *float64 `json:"cob"`
	// Suggested is the reserved reason the site suggests, nil when it cannot say, and Reasons those it can be given
	Suggested *string  `json:"suggested"`
	Reasons   []string `json:"reasons"`
}

// ReviewReason is the reserved reason a person gives a record of the Review page
type ReviewReason struct {
	Reason string `json:"reason"`
}
