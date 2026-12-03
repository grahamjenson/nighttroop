package sitemodels

import (
	"cmp"
	"slices"
	"time"
)

// MealBefore is how long before an intervention a meal is looked for, as the meal whose insulin led to it
const MealBefore = 4 * time.Hour

// placeDays is the fewest days with an intervention against a side in an hour of the day for the hour to be a place,
// so one bad day is not a place, and placesOfASide the most places of a side
const (
	placeDays     = 2
	placesOfASide = 4
)

// InterventionPlace is hours of the day in a row where interventions against one side came back: in each hour, ones
// on placeDays days or more. It has what was known at them and what the profiles had in force then, to see where
// things went wrong and in what conditions. It says nothing of what to change.
type InterventionPlace struct {
	// Against is "low" or "high". From is its first hour of the day, 0 to 23, and Hours how many hours in a row it
	// is, so From 22 and Hours 3 is 22:00 to 01:00.
	Against string `json:"against"`
	From    int64  `json:"from"`
	Hours   int64  `json:"hours"`
	// Count is how many interventions are in it, and Days on how many days of the period
	Count int64 `json:"count"`
	Days  int64 `json:"days"`
	// The median of the glucose (in the settings' units), IOB and COB at them, each nil with none known
	Glucose *float64 `json:"glucose"`
	IOB     *float64 `json:"iob"`
	COB     *float64 `json:"cob"`
	// How many were given while glucose was falling or rising, with a meal in the MealBefore before them, and with
	// an intervention against the other side before them, as a correction that led to a low
	Falling    int64 `json:"falling"`
	Rising     int64 `json:"rising"`
	AfterMeal  int64 `json:"after_meal"`
	AfterOther int64 `json:"after_other"`
	// The lowest and the highest of what the profiles had in force at them, each nil when none had it
	Basal       *Span `json:"basal"`
	Sensitivity *Span `json:"sensitivity"`
	CarbRatio   *Span `json:"carb_ratio"`
	LowTarget   *Span `json:"low_target"`
	HighTarget  *Span `json:"high_target"`
}

// Span is the lowest and the highest of values, the same when they are one value
type Span struct {
	Min float64 `json:"min"`
	Max float64 `json:"max"`
}

// PlacesOf are the places of interventions, each with its Intervention and its time of day in location: for each
// side, the hours in a row that each have interventions on placeDays days or more, the most days first, then the
// most interventions, at most placesOfASide of a side. Hours in a row go on past midnight.
func PlacesOf(items []*ReviewItem, location *time.Location) []*InterventionPlace {
	var places []*InterventionPlace
	for _, against := range []string{"low", "high"} {
		var hours [24][]*ReviewItem
		for _, item := range items {
			if item.Intervention != nil && *item.Intervention == against {
				hour := time.UnixMilli(item.OccurredAt).In(location).Hour()
				hours[hour] = append(hours[hour], item)
			}
		}
		busy := func(hour int) bool { return daysOf(hours[(hour+24)%24], location) >= placeDays }
		var ofSide []*InterventionPlace
		for hour := range 24 {
			// A place starts at a busy hour after one that is not, so one past midnight is found once, from its start
			if !busy(hour) || busy(hour-1) {
				continue
			}
			var in []*ReviewItem
			length := 0
			for length < 24 && busy(hour+length) {
				in = append(in, hours[(hour+length)%24]...)
				length++
			}
			ofSide = append(ofSide, placeOf(against, int64(hour), int64(length), in, location))
		}
		// Every hour is busy
		if len(ofSide) == 0 && busy(0) {
			var in []*ReviewItem
			for _, items := range hours {
				in = append(in, items...)
			}
			ofSide = append(ofSide, placeOf(against, 0, 24, in, location))
		}
		slices.SortStableFunc(ofSide, func(a, b *InterventionPlace) int {
			return cmp.Or(cmp.Compare(b.Days, a.Days), cmp.Compare(b.Count, a.Count), cmp.Compare(a.From, b.From))
		})
		places = append(places, ofSide[:min(len(ofSide), placesOfASide)]...)
	}
	return places
}

// daysOf is on how many days of location the items are
func daysOf(items []*ReviewItem, location *time.Location) int64 {
	days := map[string]bool{}
	for _, item := range items {
		days[time.UnixMilli(item.OccurredAt).In(location).Format(time.DateOnly)] = true
	}
	return int64(len(days))
}

// placeOf is a place of its interventions
func placeOf(against string, from, hours int64, items []*ReviewItem, location *time.Location) *InterventionPlace {
	place := &InterventionPlace{Against: against, From: from, Hours: hours, Count: int64(len(items)), Days: daysOf(items, location)}
	var glucose, iob, cob []float64
	for _, item := range items {
		glucose, iob, cob = appendKnown(glucose, item.Reading), appendKnown(iob, item.IOB), appendKnown(cob, item.COB)
		if item.Falling {
			place.Falling++
		}
		if item.Rising {
			place.Rising++
		}
		if item.MealMinutes != nil {
			place.AfterMeal++
		}
		if item.Previous != nil && *item.Previous != against {
			place.AfterOther++
		}
		if then := item.Profile; then != nil {
			place.Basal, place.Sensitivity, place.CarbRatio = widen(place.Basal, then.Basal), widen(place.Sensitivity, then.Sensitivity), widen(place.CarbRatio, then.CarbRatio)
			place.LowTarget, place.HighTarget = widen(place.LowTarget, then.LowTarget), widen(place.HighTarget, then.HighTarget)
		}
	}
	place.Glucose, place.IOB, place.COB = median(glucose), median(iob), median(cob)
	return place
}

// appendKnown is the values with the value, when it is known
func appendKnown(values []float64, value *float64) []float64 {
	if value == nil {
		return values
	}
	return append(values, *value)
}

// widen is the span with the value in it, when it is known
func widen(span *Span, value *float64) *Span {
	switch {
	case value == nil:
		return span
	case span == nil:
		return &Span{Min: *value, Max: *value}
	}
	return &Span{Min: min(span.Min, *value), Max: max(span.Max, *value)}
}

// median is the middle of the values, the mean of the two middle ones of an even number, or nil with none
func median(values []float64) *float64 {
	if len(values) == 0 {
		return nil
	}
	values = slices.Sorted(slices.Values(values))
	middle := len(values) / 2
	if len(values)%2 == 1 {
		return &values[middle]
	}
	return new((values[middle-1] + values[middle]) / 2)
}
