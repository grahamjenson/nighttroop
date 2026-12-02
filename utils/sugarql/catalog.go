package sugarql

// This file is the proposal's catalog: every alarm and every suggested reason of today, written as a rule. Nothing
// uses it yet. Its tests check each against the code it would take the place of (utils/alarms, utils/reasons).

// The metrics the catalog's rules ask of. Glucose is in mg/dL. Insulin is what a person gave, not a loop's own doses.
const (
	Glucose    = "glucose"     // Set: a reading
	COB        = "cob"         // Set: the carbs on board a loop reports
	Carbs      = "carbs"       // Add: grams eaten
	Insulin    = "insulin"     // Add: units a person gave
	SiteChange = "site_change" // Add: a site change or a cannula fill
	Status     = "status"      // Set: a device said something of itself
	Battery    = "battery"     // Set: a device's battery, a percent
	Charging   = "charging"    // Set: 1 while a device charges, 0 while not
	// Add: a record whose reason is an intervention, with the label against: "low" or "high"
	Intervention = "intervention"
)

// Catalog is the metrics of the catalog and the kind of each: what a series knows of a metric it has no value of,
// and what a rule a person writes can ask of
var Catalog = Schema{
	Glucose: {State, "glucose"}, COB: {State, "grams"}, Battery: {State, "percent"}, Status: {State, "number"}, Charging: {State, "number"},
	Carbs: {Event, "grams"}, Insulin: {Event, "units"}, SiteChange: {Event, "number"}, Intervention: {Event, "number"},
}

// AlarmRules are the alarms, each named by its alarms.Type. The variables are the person's alarm settings. A rule of
// glucose is asked at the newest reading (Series.Newest); no_data and device_battery are asked now (Series.Now), and
// device_battery of each device: its metrics have the label device, and it is asked of Series.With("device", name).
var AlarmRules = MustRules(
	"urgent_low", "last_over_time(glucose) < $urgent_low",
	"low", "glucose < $low for $low_minutes",
	"predicted_low", "delta(glucose[15m]) < 0 and predict_linear(glucose[15m], $predict_minutes) < $low",
	"urgent_high", "last_over_time(glucose) > $urgent_high",
	"high", "glucose > $high for $high_minutes",
	"fast_rise", "delta(glucose[$rise_minutes]) >= $rise",
	"fast_drop", "delta(glucose[$drop_minutes]) <= -$drop",
	"no_data", "count_over_time(glucose) > 0 and absent_over_time(glucose[$no_data_minutes])",
	"device_battery", "(last_over_time(battery) < $percent and not last_over_time(charging) = 1) or (count_over_time(status) > 0 and absent_over_time(status[$battery_minutes]))",
)

// Parts of the suggestion rules, so each rule says what it is of in the same words
const (
	fewCarbsAlone  = "carbs <= 20 and no insulin within 30m"
	moreCarbsAlone = "carbs > 20 and no insulin within 30m"
	doseAlone      = "insulin and no carbs within 30m"
	unknown        = "no glucose for 15m"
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
	"meal", moreCarbsAlone+" and (no glucose for 15m or glucose >= $low)",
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
