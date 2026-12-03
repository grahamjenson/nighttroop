// Package reasons is why a person gave insulin, ate carbs, or set a temp target, override or profile switch: the
// reasons the site reserves, which of them are interventions, what an app's own reason is of them, and the reason to
// suggest for a record that has none. The goal they serve is the most time in range with the fewest interventions.
package reasons

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"

	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/settings"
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

// Parts of the signals, so each says what it is of in the same words: a few carbs are 20 g or less, the most that
// treat a low or are entered only so a loop doses, and alone is with none of the other kind 30 minutes or less away
const (
	fewCarbsAlone  = "carbs <= 20 and no insulin within 30m"
	moreCarbsAlone = "carbs > 20 and no insulin within 30m"
	doseAlone      = "insulin and no carbs within 30m"
	night          = "hour < 6"
	inRange        = "glucose >= $low and glucose <= $high"
)

// Signal is a sign that a record is of a reason: a SugarQL rule asked at the record's time, and how much it counts
// when it is true. Vars are the rule's variables.
type Signal struct {
	Reason string
	Weight float64
	Query  sugarql.Query
	Vars   sugarql.Vars
}

// Signals are the signs a record is asked of
type Signals []Signal

// The weights of the signals. A prime is the surest sign, then carbs and a dose together, which are a meal. A sign
// of glucose, or of an alarm, is the least.
const (
	sure   = 6.0
	strong = 4.0
	weak   = 2.0
	// least is the least weight a reason must have to be suggested
	least = weak
)

// signal is a signal of a rule written in the code
func signal(reason string, weight float64, rule string) Signal {
	return Signal{Reason: reason, Weight: weight, Query: sugarql.MustParse(rule)}
}

// RangeSignals are the signs of a record and of the glucose near it, with the range as the variables low, high and
// near_low, 20 mg/dL over low. Insulin is what a person gave, not a loop's own doses.
//
//  1. Carbs and a dose 15 minutes or less apart, or a dose up to 30 minutes before its carbs, are a meal.
//  2. A dose of 2 U or less in the 15 minutes after a site change is a prime.
//  3. A few carbs alone are low while below the range, prevent-low while in range and near the low or falling, and
//     high while above the range, entered so a loop gives insulin.
//  4. More carbs alone are a meal a loop doses for, unless glucose is below the range.
//  5. A dose alone is high while above the range, a meal while a loop has 10 g or more of carbs on board, and
//     prevent-high while in range and rising.
//
// Glucose says one intervention of a side: low below the range, prevent-low or prevent-high in it, and high above
// it, so the signs of one side do not outweigh each other.
//  6. In the night, a few carbs alone or a dose alone are an intervention: low or high with no reading, and
//     prevent-low or prevent-high in range.
var RangeSignals = Signals{
	signal(Meal, strong, "insulin then carbs within 30m"),
	signal(Meal, strong, "carbs then insulin within 15m"),
	signal(Meal, strong, "carbs and insulin in last 30m"),
	signal(Meal, strong, "insulin and carbs in last 15m"),
	signal(Prime, sure, "insulin <= 2 and site_change in last 15m"),
	signal(TreatLow, weak, fewCarbsAlone+" and glucose < $low"),
	signal(PreventLow, weak, fewCarbsAlone+" and "+inRange+" and (glucose < $near_low or delta(glucose[15m]) <= -15)"),
	signal(TreatHigh, weak, fewCarbsAlone+" and glucose > $high"),
	signal(Meal, weak, moreCarbsAlone+" and (no glucose or glucose >= $low)"),
	signal(TreatHigh, weak, doseAlone+" and glucose > $high"),
	signal(Meal, weak, doseAlone+" and cob >= 10"),
	signal(PreventHigh, weak, doseAlone+" and "+inRange+" and delta(glucose[15m]) >= 15"),
	signal(TreatLow, weak, night+" and "+fewCarbsAlone+" and no glucose"),
	signal(PreventLow, weak, night+" and "+fewCarbsAlone+" and "+inRange),
	signal(TreatHigh, weak, night+" and "+doseAlone+" and no glucose"),
	signal(PreventHigh, weak, night+" and "+doseAlone+" and "+inRange),
}

// alarmSignals are, for each kind of alarm, the reason of a record its alarm was active near: in the 20 minutes
// before carbs, or the 30 before a dose. Carbs while low are low, and while glucose falls in range, prevent-low. A
// dose while high is high, and while glucose rises in range, prevent-high. An urgent alarm is
// half a sign, as the alarm that is not urgent is almost always active with it.
var alarmSignals = map[alarms.Type]struct {
	record, reason, also string
	weight               float64
}{
	alarms.UrgentLow:    {"carbs", TreatLow, "", weak / 2},
	alarms.Low:          {"carbs", TreatLow, "", weak},
	alarms.PredictedLow: {"carbs", PreventLow, inRange, weak},
	alarms.FastDrop:     {"carbs", PreventLow, inRange, weak},
	alarms.UrgentHigh:   {"insulin", TreatHigh, "", weak / 2},
	alarms.High:         {"insulin", TreatHigh, "", weak},
	alarms.FastRise:     {"insulin", PreventHigh, inRange, weak},
}

// SignalsOf are the signals of a site's settings: RangeSignals with its range, and a signal of each of its alarms
// that says a reason, turned on or not, with the alarm's settings. An alarm's low and high are the range's.
func SignalsOf(v settings.SettingsValues) Signals {
	rangeVars := sugarql.Vars{"low": float64(v.Range.LowMgdl), "high": float64(v.Range.HighMgdl), "near_low": float64(v.Range.LowMgdl) + nearLowMgdl}
	signals := Signals{}
	for _, s := range RangeSignals {
		signals = append(signals, Signal{Reason: s.Reason, Weight: s.Weight, Query: s.Query, Vars: rangeVars})
	}
	for _, alarm := range alarms.Every(v) {
		of, ok := alarmSignals[alarm.Type()]
		if !ok {
			continue
		}
		window := "30m"
		if of.record == "carbs" {
			window = "20m"
		}
		rule := of.record + " and (" + alarm.Rule().String() + ") in last " + window
		if of.also != "" {
			rule += " and " + of.also
		}
		vars := maps.Clone(rangeVars)
		maps.Copy(vars, alarm.Vars())
		signals = append(signals, Signal{Reason: of.reason, Weight: of.weight, Query: sugarql.MustParse(rule), Vars: vars})
	}
	return signals
}

// Rank is the reserved reasons the record at a time is likely of, the most likely first, and the one to suggest, ""
// when the signals cannot say. The weights of the signals true of a site's series are summed for each reason. A
// reason with a weight is ranked, the most weight first, and those with the same weight as Reserved has them. The
// first is suggested when it has at least least, and more than any other. The series has the record itself, and its
// hours are the site's.
func (signals Signals) Rank(s *sugarql.Series, at time.Time) (ranked []string, suggested string, err error) {
	totals := map[string]float64{}
	for _, signal := range signals {
		is, err := s.At(signal.Query, at, signal.Vars)
		if err != nil {
			return nil, "", err
		}
		if is {
			totals[signal.Reason] += signal.Weight
		}
	}
	ranked = []string{}
	for _, reason := range Reserved {
		if totals[reason] > 0 {
			ranked = append(ranked, reason)
		}
	}
	slices.SortStableFunc(ranked, func(a, b string) int { return cmp.Compare(totals[b], totals[a]) })
	if len(ranked) == 0 || totals[ranked[0]] < least || len(ranked) > 1 && totals[ranked[1]] == totals[ranked[0]] {
		return ranked, "", nil
	}
	return ranked, ranked[0], nil
}

// Suggest is the reserved reason Rank suggests for the record at a time, or "" when the signals cannot say
func (signals Signals) Suggest(s *sugarql.Series, at time.Time) (string, error) {
	_, suggested, err := signals.Rank(s, at)
	return suggested, err
}
