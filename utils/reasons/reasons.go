// Package reasons is why a person gave insulin, ate carbs, or set a temp target, override or profile switch: the
// reasons the site reserves, which of them are interventions, what an app's own reason is of them, and the reason to
// suggest for a record that has none. The goal they serve is the most time in range with the fewest interventions.
package reasons

import (
	"slices"
	"strings"
	"time"
)

// Kind is whether a reason is an intervention, and of which side
type Kind string

const (
	// Low is an intervention against a low: carbs to treat one or to stop one coming
	Low Kind = "low"
	// High is an intervention against a high: insulin a person gave to bring one down or to stop one coming
	High Kind = "high"
	// None is a reason that is not an intervention: a meal, exercise that was planned, a site change
	None Kind = "none"
	// Unknown is no reserved reason: a record not yet sorted, or an app's own words
	Unknown Kind = ""
)

// The reserved reasons. They are lowercase with hyphens, so none is what an app sends.
const (
	TreatLow    = "low"
	PreventLow  = "prevent-low"
	TreatHigh   = "high"
	PreventHigh = "prevent-high"
	Meal        = "meal"
	Exercise    = "exercise"
	EatingSoon  = "eating-soon"
	Basal       = "basal"
	Prime       = "prime"
	Sick        = "sick"
	Sleep       = "sleep"
	Automation  = "automation"
	Other       = "other"
)

// kinds is each reserved reason and whether it is an intervention
var kinds = map[string]Kind{TreatLow: Low, PreventLow: Low, TreatHigh: High, PreventHigh: High, Meal: None, Exercise: None,
	EatingSoon: None, Basal: None, Prime: None, Sick: None, Sleep: None, Automation: None, Other: None}

// Reserved are the reserved reasons, the interventions first
var Reserved = []string{TreatLow, PreventLow, TreatHigh, PreventHigh, Meal, Exercise, EatingSoon, Basal, Prime, Sick, Sleep, Automation, Other}

// ForCarbs and ForInsulin are the reserved reasons a person can give carbs and insulin. Carbs can be against a high:
// a person enters carbs so that a loop gives insulin, or does not withhold it. Insulin is never against a low., and ForModes those of what
// changes how a loop doses for a time: a temp target, an override or a profile switch
var (
	ForCarbs   = []string{TreatLow, PreventLow, TreatHigh, PreventHigh, Meal, Exercise, Other}
	ForInsulin = []string{TreatHigh, PreventHigh, Meal, Basal, Prime, Other}
	ForModes   = []string{TreatLow, PreventLow, TreatHigh, PreventHigh, Exercise, EatingSoon, Sick, Sleep, Automation, Other}
)

// KindOf is whether a reason is an intervention. Only a reserved reason is known: an app's own words are Unknown
// until FromApp or a person says what they are.
func KindOf(reason *string) Kind {
	if reason == nil {
		return Unknown
	}
	return kinds[*reason]
}

// IsReserved is whether a reason is one the site reserves
func IsReserved(reason string) bool { return slices.Contains(Reserved, reason) }

// appReasons are the reasons apps send as they are, lowercase: AAPS's temp target reasons and Loop's pre-meal override
var appReasons = map[string]string{"hypo": TreatLow, "eating soon": EatingSoon, "pre-meal": EatingSoon, "premeal": EatingSoon,
	"activity": Exercise, "automation": Automation}

// appWords are words in a name a person gave a preset, as Loop's "🏃 Running", and the reserved reason each is of
var appWords = []struct{ word, reason string }{{"run", Exercise}, {"gym", Exercise}, {"workout", Exercise}, {"exercise", Exercise},
	{"sport", Exercise}, {"sick", Sick}, {"ill", Sick}, {"sleep", Sleep}, {"night", Sleep}}

// FromApp is the reserved reason an app's reason is of, and whether it is one: AAPS's Hypo is low, its Eating Soon
// and Loop's pre-meal are eating-soon, its Activity and a preset named for exercise are exercise, and so on. AAPS's
// Custom and Wear, Loop's Custom Override, and a name it does not know say nothing, so a person sorts them.
func FromApp(reason string) (string, bool) {
	lower := strings.ToLower(strings.TrimSpace(reason))
	if IsReserved(lower) {
		return lower, true
	}
	if reserved, ok := appReasons[lower]; ok {
		return reserved, true
	}
	// A word of the name, without its emoji and punctuation
	for _, word := range strings.FieldsFunc(lower, func(r rune) bool { return r < 'a' || r > 'z' }) {
		for _, known := range appWords {
			if word == known.word || strings.HasPrefix(word, known.word) && known.word != "ill" {
				return known.reason, true
			}
		}
	}
	return "", false
}

// Record is what is known of a dose or of carbs when a reason is suggested for it. Mgdl is the glucose then, and
// Falling whether it was going down by 5 mg/dL or more in 5 minutes; both are nil and false with no reading.
type Record struct {
	At time.Time
	// Carbs in grams, for food, or Units of insulin a person gave, for a dose
	Carbs, Units float64
	// Mgdl is the glucose when it was given, and LowMgdl and HighMgdl the range then
	Mgdl              *float64
	Falling           bool
	LowMgdl, HighMgdl float64
	// PairedWithin is how long it is from the nearest of the other (a dose for carbs, carbs for a dose), nil with none
	// in the hours around it, and AfterSiteChange whether a site or pod change was in the 15 minutes before a dose
	PairedWithin    *time.Duration
	AfterSiteChange bool
	// Night is whether it was given in the night, where the person is (see IsNight)
	Night bool
}

// IsNight is whether a time is in the night, from midnight until 6 in the morning of its timezone, when a person
// sleeps: carbs or a dose given then are most likely an intervention
func IsNight(at time.Time) bool { return at.Hour() < 6 }

const (
	// mealWindow is how near carbs and a dose are to be a meal, and aloneWindow how far a dose is from carbs to be
	// a correction
	mealWindow  = 15 * time.Minute
	aloneWindow = 30 * time.Minute
	// lowTreatmentCarbs is the most carbs that treat a low: more is a meal or a snack
	lowTreatmentCarbs = 20.0
	// nearLowMgdl is how far above the range's low glucose is still near a low
	nearLowMgdl = 20.0
)

// Suggest is the reserved reason a record is most likely of, or "" when it cannot say. The first that fits: carbs and
// a dose together are a meal; a few carbs alone while low are low, and while near low or falling are prevent-low; a
// carbs alone while high are high, entered so a loop gives insulin; a dose just after a site change is a prime; a dose alone while high is high. In the night, a few carbs alone or a dose
// alone are an intervention whatever glucose is: low or high with no reading, and prevent-low or prevent-high with one.
func Suggest(r Record) string {
	paired := r.PairedWithin != nil && *r.PairedWithin <= mealWindow
	alone := r.PairedWithin == nil || *r.PairedWithin > aloneWindow
	switch {
	case paired:
		return Meal
	case r.Carbs > 0 && r.Carbs <= lowTreatmentCarbs && alone && r.Mgdl != nil && *r.Mgdl < r.LowMgdl:
		return TreatLow
	case r.Carbs > 0 && r.Carbs <= lowTreatmentCarbs && alone && r.Mgdl != nil && (*r.Mgdl < r.LowMgdl+nearLowMgdl || r.Falling && *r.Mgdl < r.HighMgdl):
		return PreventLow
	case r.Carbs > 0 && alone && r.Mgdl != nil && *r.Mgdl > r.HighMgdl:
		// Carbs entered while high, with no dose, are most likely to make a loop give insulin
		return TreatHigh
	case r.Units > 0 && r.AfterSiteChange:
		return Prime
	case r.Units > 0 && alone && r.Mgdl != nil && *r.Mgdl > r.HighMgdl:
		return TreatHigh
	case r.Night && alone && r.Carbs > 0 && r.Carbs <= lowTreatmentCarbs && r.Mgdl == nil:
		return TreatLow
	case r.Night && alone && r.Carbs > 0 && r.Carbs <= lowTreatmentCarbs:
		return PreventLow
	case r.Night && alone && r.Units > 0 && r.Mgdl == nil:
		return TreatHigh
	case r.Night && alone && r.Units > 0:
		return PreventHigh
	}
	return ""
}
