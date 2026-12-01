package buckets

// This file is the proposal's catalog: every alarm and every suggested reason of today, written as a rule. Nothing
// uses it yet. Its tests check each against the code it would take the place of (utils/alarms, utils/reasons).

// The signals the catalog's rules ask of. Glucose is in mg/dL. Insulin is what a person gave, not a loop's own doses.
const (
	Glucose    = "glucose"     // Set: a reading
	COB        = "cob"         // Set: the carbs on board a loop reports
	Carbs      = "carbs"       // Add: grams eaten
	Insulin    = "insulin"     // Add: units a person gave
	SiteChange = "site_change" // Add: a site change or a cannula fill
	Status     = "status"      // Set: a device said something of itself
	Battery    = "battery"     // Set: a device's battery, a percent
	Charging   = "charging"    // Set: 1 while a device charges, 0 while not
)

// AlarmRules are the alarms, each named by its alarms.Type. The variables are the person's alarm settings. A rule of
// glucose is asked at the newest reading (Series.Newest); no_data and device_battery are asked now (Series.Now), and
// device_battery of a series of one device.
var AlarmRules = MustRules(
	"urgent_low", "last(glucose) < $urgent_low",
	"low", "glucose < $low for $low_minutes",
	"predicted_low", "delta(glucose, 15m) < 0 and ahead(glucose, $predict_minutes) < $low",
	"urgent_high", "last(glucose) > $urgent_high",
	"high", "glucose > $high for $high_minutes",
	"fast_rise", "delta(glucose, $rise_minutes) >= $rise",
	"fast_drop", "delta(glucose, $drop_minutes) <= -$drop",
	"no_data", "count(glucose) > 0 and no glucose for $no_data_minutes",
	"device_battery", "(last(battery) < $percent and not last(charging) = 1) or (count(status) > 0 and no status for $battery_minutes)",
)

// Parts of the suggestion rules, so each rule says what it is of in the same words
const (
	fewCarbsAlone  = "carbs <= 20 and no insulin within 30m"
	moreCarbsAlone = "carbs > 20 and no insulin within 30m"
	doseAlone      = "insulin and no carbs within 30m"
	unknown        = "not glucose >= 0"
	night          = "hour < 6"
)

// SuggestionRules are the reason to suggest for a dose or for carbs, asked at the record's time: the first that is
// true, each named by its reserved reason. The variables are the range: low, high, and near_low, 20 mg/dL over low.
var SuggestionRules = MustRules(
	"meal", "carbs and (insulin within 15m or insulin in last 30m)",
	"meal", "insulin and (carbs within 15m or carbs in next 30m)",
	"prime", "insulin <= 2 and site_change in last 15m",
	"low", fewCarbsAlone+" and glucose < $low",
	"prevent-low", fewCarbsAlone+" and (glucose < $near_low or (delta(glucose, 15m) <= -15 and glucose <= $high))",
	"high", fewCarbsAlone+" and glucose > $high",
	"meal", moreCarbsAlone+" and not glucose < $low",
	"high", doseAlone+" and glucose > $high",
	"meal", doseAlone+" and cob >= 10",
	"prevent-high", doseAlone+" and delta(glucose, 15m) >= 15 and glucose >= $low",
	"low", night+" and "+fewCarbsAlone+" and "+unknown,
	"prevent-low", night+" and "+fewCarbsAlone,
	"high", night+" and "+doseAlone+" and "+unknown,
	"prevent-high", night+" and "+doseAlone,
)
