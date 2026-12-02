package sugarql

import "time"

// This file is the catalog: every alarm and every suggested reason, written as a rule. The alarms are checked by
// their rules (utils/alarms). Nothing uses the suggestion rules yet: their tests check each against the code it would
// take the place of (utils/reasons).

// The metrics of the catalog. A State has a value at every time, which stands until the next, for at most its hold:
// a rule compares it at any minute. An Event is in the minute it happened and no other: a rule asks whether one was
// near. Glucose is in mg/dL. Insulin is what a person gave, not a loop's own doses.
const (
	// States
	Glucose  = "glucose"  // the newest glucose reading; stands 15 minutes
	IOB      = "iob"      // the insulin on board a loop reports, in units; stands 15 minutes
	COB      = "cob"      // the carbs on board a loop reports, in grams; stands 15 minutes
	Basal    = "basal"    // the rate insulin is given at, in U/hr, a temp basal's while one runs; stands until the next
	Battery  = "battery"  // a device's battery, a percent; stands 1 hour
	Charging = "charging" // 1 while a device charges, 0 while not; stands 1 hour

	// Events
	GlucoseReading = "glucose_reading" // a reading came, of its mg/dL: what glucose is the newest of
	DeviceStatus   = "device_status"   // a device said something of itself
	Carbs          = "carbs"           // grams eaten
	Insulin        = "insulin"         // units a person gave
	TempBasal      = "temp_basal"      // a temp basal was set, at a rate in U/hr
	SiteChange     = "site_change"     // a site change or a cannula fill
	// a record whose reason is an intervention, with the label against: "low" or "high"
	Intervention = "intervention"
)

// Catalog is the metrics of the catalog and what each is: what a series knows of a metric it has no value of, and
// what a rule a person writes can ask of
var Catalog = Schema{
	Glucose: {Kind: State, Type: "glucose", Of: GlucoseReading}, IOB: {Kind: State, Type: "units"}, COB: {Kind: State, Type: "grams"},
	Basal:   {Kind: State, Type: "rate", Hold: Day},
	Battery: {Kind: State, Type: "percent", Hold: time.Hour}, Charging: {Kind: State, Type: "number", Hold: time.Hour},
	GlucoseReading: {Kind: Event, Type: "glucose"}, DeviceStatus: {Kind: Event, Type: "number"},
	Carbs: {Kind: Event, Type: "grams"}, Insulin: {Kind: Event, Type: "units"}, TempBasal: {Kind: Event, Type: "rate"},
	SiteChange: {Kind: Event, Type: "number"}, Intervention: {Kind: Event, Type: "number"},
}

// AlarmRules are the alarms, each named by its alarms.Type. The variables are the person's alarm settings. A rule of
// glucose is asked at the newest reading (Series.Newest); no_data and device_battery are asked now (Series.Now), and
// device_battery of each device: its metrics have the label device, and it is asked of Series.With("device", name).
var AlarmRules = MustRules(
	"urgent_low", "last_over_time(glucose) < $urgent_low",
	"low", "glucose < $low for $low_minutes",
	// The readings a trend is of are 5 minutes apart or more, so two close together do not make a steep one
	"predicted_low", "delta(glucose[15m]) < 0 and count_over_time(glucose_reading[10m] offset 5m) > 0 and extrapolate(glucose[15m], $predict_minutes) < $low",
	"urgent_high", "last_over_time(glucose) > $urgent_high",
	"high", "glucose > $high for $high_minutes",
	"fast_rise", "delta(glucose[$rise_minutes]) >= $rise",
	"fast_drop", "delta(glucose[$drop_minutes]) <= -$drop",
	"no_data", "count_over_time(glucose_reading) > 0 and no glucose_reading for $no_data_minutes",
	"device_battery", "(last_over_time(battery) < $percent and not last_over_time(charging) = 1) or (count_over_time(device_status) > 0 and no device_status for $battery_minutes)",
)

// Parts of the suggestion rules, so each rule says what it is of in the same words
const (
	fewCarbsAlone  = "carbs <= 20 and no insulin within 30m"
	moreCarbsAlone = "carbs > 20 and no insulin within 30m"
	doseAlone      = "insulin and no carbs within 30m"
	unknown        = "no glucose_reading for 15m"
	night          = "hour < 6"
)

// SuggestionRules are the reason to suggest for a dose or for carbs, asked at the record's time: the first that is
// true, each named by its reserved reason. The variables are the range: low, high, and near_low, 20 mg/dL over low.
var SuggestionRules = MustRules(
	"meal", "insulin then carbs within 30m",
	"meal", "carbs then insulin within 15m",
	"meal", "carbs and insulin in last 30m",
	"meal", "insulin and carbs in last 15m",
	"prime", "insulin <= 2 and site_change in last 15m",
	"low", fewCarbsAlone+" and glucose < $low",
	"prevent-low", fewCarbsAlone+" and (glucose < $near_low or (delta(glucose[15m]) <= -15 and glucose <= $high))",
	"high", fewCarbsAlone+" and glucose > $high",
	"meal", moreCarbsAlone+" and (no glucose_reading for 15m or glucose >= $low)",
	"high", doseAlone+" and glucose > $high",
	"meal", doseAlone+" and cob >= 10",
	"prevent-high", doseAlone+" and delta(glucose[15m]) >= 15 and glucose >= $low",
	"low", night+" and "+fewCarbsAlone+" and "+unknown,
	"prevent-low", night+" and "+fewCarbsAlone,
	"high", night+" and "+doseAlone+" and "+unknown,
	"prevent-high", night+" and "+doseAlone,
)

// ChainRules are what the Interventions report asks: an intervention that another followed within 6 hours, as a dose
// against a high and then carbs against a low. Series.Matches says when each of the two was.
var ChainRules = MustRules(
	"low_after_high", `intervention{against="high"} then intervention{against="low"} within 6h`,
	"high_after_low", `intervention{against="low"} then intervention{against="high"} within 6h`,
)
