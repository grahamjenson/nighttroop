package sugarql

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A rule a person wrote is checked, and each thing wrong with it is said with its code and where it is
func TestARuleAPersonWroteIsChecked(t *testing.T) {
	named := Check{Metrics: Catalog, Vars: []string{"low", "high"}, MaxSpan: 24 * time.Hour}
	bounded := Check{Metrics: Catalog, Vars: []string{"low", "minutes"}, MaxSpan: 24 * time.Hour, MaxCost: 10_000}
	metrics := "use basal, battery, carbs, charging, cob, device_status, glucose, glucose_reading, hour, insulin, intervention, iob, site_change, temp_basal"
	tests := []struct {
		rule   string
		check  Check
		issues []Issue
	}{
		// Rules with nothing wrong
		{"glucose < $low for 15m and (carbs or insulin in last 30m)", named, nil},
		{`hour < 6 and no glucose_reading for 15m and battery{device="phone"} < 20`, named, nil},
		{"battery{device=$device} < 20", Check{Values: Vars{"device": "phone"}}, nil},
		{"battery{device=$device} < 20", Check{Vars: []string{"percent"}}, []Issue{{"unknown_variable", "$device is not a variable: use $percent", 15, "$device"}}},
		{"battery{device=$device} < 20", Check{Values: Vars{"device": 3}}, []Issue{{"out_of_range", "$device of 3 is not text, as the value of a label is", 15, "$device"}}},
		{"glucose < $low for $minutes", bounded, nil},
		{"count_over_time(glucose[1h]) > 0", bounded, nil},
		{"carbs then insulin within 2h then glucose < 70 within 2h", bounded, nil},
		// With nothing to check against, only what is not a rule is wrong
		{"glucos < $lo for 90d", Check{}, nil},
		{"count_over_time(glucos) > $lo", Check{}, nil},
		// A string that is not a rule: where it stops being one
		{"glucose < ", named, []Issue{{"syntax", `a number is expected, not ""`, 10, ""}}},
		{"(glucose < 70 and carbs", named, []Issue{{"syntax", `")" is expected, not ""`, 23, ""}}},
		{"glucose < 70) and carbs", named, []Issue{{"syntax", `")" is not expected`, 12, ")"}}},
		{"glucose < 70 und carbs", named, []Issue{{"syntax", `"und" is not expected`, 13, "und"}}},
		{"glucose < 70 and or carbs", named, []Issue{{"syntax", `"or" is not a metric`, 17, "or"}}},
		{"glucose < 70 for 15", named, []Issue{{"syntax", `a length of time is expected, as 20m, not "15"`, 17, "15"}}},
		{"lowest(glucose[15m]) < 70", named, []Issue{{"unknown_function", `"lowest" is not a function`, 0, "lowest"}}},
		// A rule that reads, with every metric, variable and time that is wrong, in the order they are written
		{"glucos < $lo and carb > 20 for 2d", named, []Issue{
			{"unknown_metric", `"glucos" is not a metric: ` + metrics, 0, "glucos"},
			{"unknown_variable", "$lo is not a variable: use $high, $low", 9, "$lo"},
			{"unknown_metric", `"carb" is not a metric: ` + metrics, 17, "carb"},
			{"span_too_long", "48h is too long: a rule looks at most 24h", 31, "2d"},
		}},
		{"no glucos for 15m or delta(bg[$mins]) < -$drop then carbs within $wait", named, []Issue{
			{"unknown_metric", `"glucos" is not a metric: ` + metrics, 3, "glucos"},
			{"unknown_metric", `"bg" is not a metric: ` + metrics, 27, "bg"},
			{"unknown_variable", "$mins is not a variable: use $high, $low", 30, "$mins"},
			{"unknown_variable", "$drop is not a variable: use $high, $low", 41, "$drop"},
			{"unknown_variable", "$wait is not a variable: use $high, $low", 65, "$wait"},
		}},
		{"glucos < 70 or glucos > 180", named, []Issue{{"unknown_metric", `"glucos" is not a metric: ` + metrics, 0, "glucos"}}},
		{"delta(glucose[0.5m]) < 0", named, []Issue{{"never_known", "delta needs 2 values, and a range of 0m has 1", 0, "delta"}}},
		// Types: each number is one of its type, and each variable is of one type
		{"glucose < 3.9", named, []Issue{{"out_of_range", "3.9 is outside glucose: 20 to 1000 mg/dL", 10, "3.9"}}},
		{"glucose < -70", named, []Issue{{"out_of_range", "glucose is not less than 0", 10, "-"}}},
		{"battery < 120 and hour < 24 and insulin > 0.5", named, []Issue{
			{"out_of_range", "120 is outside percent: 0 to 100 %", 10, "120"},
			{"out_of_range", "24 is outside hour: 0 to 23 h", 25, "24"}}},
		{"delta(glucose[15m]) <= -15 and count_over_time(glucose[1h]) > 2.5", named, []Issue{
			{"out_of_range", "2.5 is not a whole number, as count is", 62, "2.5"}}},
		{"glucose < $low and carbs > $low", named, []Issue{
			{"type_conflict", "$low is compared as glucose and as grams: use two variables", 10, "$low"}}},
		{"glucose < $low::percent", named, []Issue{{"type_conflict", "$low is compared as glucose, not percent", 10, "$low::percent"}}},
		{"glucose < $low::bgl", named, []Issue{
			{"unknown_type", `"bgl" is not a type: use count, glucose, glucose_change, grams, hour, minutes, number, percent, rate, units`, 10, "$low::bgl"}}},
		{"device_status = $low::count and glucose < $high::glucose", named, nil},
		// The values a person gave the variables, each checked against its type
		{"glucose < $low for $minutes", Check{Metrics: Catalog, Values: Vars{"low": 70, "minutes": 15}}, nil},
		{"glucose < $low for $minutes", Check{Metrics: Catalog, Values: Vars{"low": 70}}, nil}, // $minutes has a value when it is asked
		{"glucose < $low for $minutes", Check{Metrics: Catalog, Values: Vars{"low": 3.9, "minutes": -15}}, []Issue{
			{"out_of_range", "$low of 3.9 is outside glucose: 20 to 1000 mg/dL", 10, "$low"},
			{"out_of_range", "$minutes of -15 is outside minutes: 0 to 44640 min", 19, "$minutes"}}},
		{"steps > $many::count", Check{Values: Vars{"many": 1.5}}, []Issue{
			{"out_of_range", "$many of 1.5 is not a whole number, as count is", 8, "$many::count"}}},
		// A rule a person wrote is bounded: a function needs a range, and a rule cannot cost too much to ask
		{"count_over_time(glucose) > 0", bounded, []Issue{
			{"no_range", "count_over_time needs a range, as count_over_time(glucose[1h]): a rule looks at most 24h", 0, "count_over_time"}}},
		{"(glucose > 180 for 24h) for 24h", bounded, []Issue{
			{"too_costly", "the rule looks at 2076481 minutes of data each time it is asked, and can look at 10000: use shorter times, or fewer windows inside windows", 0, ""}}},
		{"(glucose > 180 within 3h) for 3h", bounded, []Issue{
			{"too_costly", "the rule looks at 65341 minutes of data each time it is asked, and can look at 10000: use shorter times, or fewer windows inside windows", 0, ""}}},
		{"(carbs in last 6h) then (insulin in last 6h) within 6h", bounded, []Issue{
			{"too_costly", "the rule looks at 130682 minutes of data each time it is asked, and can look at 10000: use shorter times, or fewer windows inside windows", 0, ""}}},
	}
	for _, tt := range tests {
		t.Run(tt.rule, func(t *testing.T) {
			query, issues := Validate(tt.rule, tt.check)
			require.Equal(t, tt.issues, issues)
			require.Equal(t, tt.issues == nil, query != nil)
		})
	}
}
