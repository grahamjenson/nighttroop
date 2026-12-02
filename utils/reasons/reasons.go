// Package reasons is why a person gave insulin, ate carbs, or set a temp target, override or profile switch: the
// reasons the site reserves, which of them are interventions, what an app's own reason is of them, and the reason to
// suggest for a record that has none. The goal they serve is the most time in range with the fewest interventions.
package reasons

import (
	"slices"
	"strings"
	"time"

	"nighttroop.t1d.nz/utils/sugarql"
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

// IsNight is whether a time is in the night, from midnight until 6 in the morning of its timezone, when a person
// sleeps: carbs or a dose given then are most likely an intervention
func IsNight(at time.Time) bool { return at.Hour() < 6 }

// nearLowMgdl is how far above the range's low glucose is still near a low
const nearLowMgdl = 20.0

// Parts of the rules, so each rule says what it is of in the same words: a few carbs are 20 g or less, the most that
// treat a low or are entered only so a loop doses, and alone is with none of the other kind 30 minutes or less away
const (
	fewCarbsAlone  = "carbs <= 20 and no insulin within 30m"
	moreCarbsAlone = "carbs > 20 and no insulin within 30m"
	doseAlone      = "insulin and no carbs within 30m"
	night          = "hour < 6"
)

// Rules are the reason to suggest for a dose or for carbs, as SugarQL rules asked at the record's time: the first
// that is true, each named by its reserved reason. Insulin is what a person gave, not a loop's own doses. The
// variables are the range: low, high, and near_low, 20 mg/dL over low.
//
//  1. Carbs and a dose 15 minutes or less apart, or a dose up to 30 minutes before its carbs, are a meal.
//  2. A dose of 2 U or less in the 15 minutes after a site change is a prime.
//  3. A few carbs alone are low while below the range, prevent-low while near the low or falling, and high while
//     above the range, entered so a loop gives insulin.
//  4. More carbs alone are a meal a loop doses for, unless glucose is below the range.
//  5. A dose alone is high while above the range, a meal while a loop has 10 g or more of carbs on board, and
//     prevent-high while in range and rising.
//  6. In the night, a few carbs alone or a dose alone are an intervention whatever glucose is: low or high with no
//     reading, and prevent-low or prevent-high with one.
var Rules = sugarql.MustRules(
	Meal, "insulin then carbs within 30m",
	Meal, "carbs then insulin within 15m",
	Meal, "carbs and insulin in last 30m",
	Meal, "insulin and carbs in last 15m",
	Prime, "insulin <= 2 and site_change in last 15m",
	TreatLow, fewCarbsAlone+" and glucose < $low",
	PreventLow, fewCarbsAlone+" and (glucose < $near_low or (delta(glucose[15m]) <= -15 and glucose <= $high))",
	TreatHigh, fewCarbsAlone+" and glucose > $high",
	Meal, moreCarbsAlone+" and (no glucose or glucose >= $low)",
	TreatHigh, doseAlone+" and glucose > $high",
	Meal, doseAlone+" and cob >= 10",
	PreventHigh, doseAlone+" and delta(glucose[15m]) >= 15 and glucose >= $low",
	TreatLow, night+" and "+fewCarbsAlone+" and no glucose",
	PreventLow, night+" and "+fewCarbsAlone,
	TreatHigh, night+" and "+doseAlone+" and no glucose",
	PreventHigh, night+" and "+doseAlone,
)

// Suggest is the reserved reason the record at a time is most likely of, or "" when the rules cannot say: the first
// of Rules that is true of a site's series, with the range the site has. The series has the record itself, and
// its hours are the site's.
func Suggest(s *sugarql.Series, at time.Time, lowMgdl, highMgdl float64) (string, error) {
	return Rules.First(s, at, sugarql.Vars{"low": lowMgdl, "high": highMgdl, "near_low": lowMgdl + nearLowMgdl})
}
