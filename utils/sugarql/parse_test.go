package sugarql

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// A rule's string and its structs are the same rule: the string parses to the structs, and the structs' string
// parses back to them
func TestARuleIsAStringOrStructs(t *testing.T) {
	glucose, insulin, carbs := Is{Metric: Glucose}, Is{Metric: Insulin}, Is{Metric: Carbs}
	under70, over180 := Is{Metric: Glucose, Op: "<", Value: Number{Value: 70}}, Is{Metric: Glucose, Op: ">", Value: Number{Value: 180}}
	span := func(m int) Span { return Span{Length: minutes(m)} }
	phone := map[string]string{"device": "phone"}
	tests := []struct {
		rule string
		want Query
	}{
		// One metric
		{"carbs", carbs},
		{"glucose < 70", under70},
		{"glucose >= $low", Is{Metric: Glucose, Op: ">=", Value: Number{Var: "low"}}},
		{"glucose != -5.5", Is{Metric: Glucose, Op: "!=", Value: Number{Value: 5.5, Negative: true}}},
		// A variable can state its type
		{"glucose < $low::glucose", Is{Metric: Glucose, Op: "<", Value: Number{Var: "low", Type: "glucose"}}},
		{"delta(glucose[$range::minutes]) <= -$drop::glucose_change", Agg{Func: "delta", Metric: Glucose, Range: Span{Var: "range"}, Op: "<=",
			Value: Number{Var: "drop", Type: "glucose_change", Negative: true}}},
		{`battery{device="phone"} < 20`, Is{Metric: Battery, Labels: phone, Op: "<", Value: Number{Value: 20}}},
		{`battery{device=$device} < $percent`, Is{Metric: Battery, LabelVars: map[string]string{"device": "device"}, Op: "<", Value: Number{Var: "percent"}}},
		{`last_over_time(battery{device=$device, kind="pump"}[1h]) < 20`, Agg{Func: "last_over_time", Metric: Battery, Labels: map[string]string{"kind": "pump"},
			LabelVars: map[string]string{"device": "device"}, Range: span(60), Op: "<", Value: Number{Value: 20}}},
		{`no device_status{device=$device} for 30m`, Window{Of: Is{Metric: DeviceStatus, LabelVars: map[string]string{"device": "device"}}, Quant: None, Dir: Back, Span: span(30)}},
		{`no battery{device="phone"} for 15m`, Window{Of: Is{Metric: Battery, Labels: phone}, Quant: None, Dir: Back, Span: span(15)}},
		// Windows
		{"no glucose for 20m", Window{Of: glucose, Quant: None, Dir: Back, Span: span(20)}},
		{"glucose > 180 for 2h", Window{Of: over180, Quant: All, Dir: Back, Span: span(120)}},
		{"insulin in last 30m", Window{Of: insulin, Quant: Any, Dir: Back, Span: span(30)}},
		{"carbs in next $window", Window{Of: carbs, Quant: Any, Dir: Next, Span: Span{Var: "window"}}},
		{"no insulin within 30m", Window{Of: insulin, Quant: None, Dir: Around, Span: span(30)}},
		{"no carbs in next 1d", Window{Of: carbs, Quant: None, Dir: Next, Span: span(1440)}},
		{"glucose < 70 for 15m at last glucose_reading", AtLast{Of: Window{Of: Is{Metric: Glucose, Op: "<", Value: Number{Value: 70}}, Quant: All, Dir: Back, Span: span(15)}, Metric: GlucoseReading}},
		{"possibly(glucose < 70 for 15m)", Possibly{Of: Window{Of: Is{Metric: Glucose, Op: "<", Value: Number{Value: 70}}, Quant: All, Dir: Back, Span: span(15)}}},
		{"possibly(carbs and insulin) at last glucose_reading", AtLast{Of: Possibly{Of: And{carbs, insulin}}, Metric: GlucoseReading}},
		{"carbs and possibly(insulin) in last 5m", And{carbs, Window{Of: Possibly{Of: insulin}, Quant: Any, Dir: Back, Span: span(5)}}},
		{"(carbs and insulin) at last glucose_reading", AtLast{Of: And{carbs, insulin}, Metric: GlucoseReading}},
		{"(not carbs) at last insulin", AtLast{Of: Not{Of: carbs}, Metric: Insulin}},
		{"carbs and (insulin at last carbs)", And{carbs, AtLast{Of: insulin, Metric: Carbs}}},
		{"(carbs and insulin) within 15m", Window{Of: And{carbs, insulin}, Quant: Any, Dir: Around, Span: span(15)}},
		// Functions over a range, as Prometheus writes them
		{"delta(glucose[15m]) <= -15", Agg{Func: "delta", Metric: Glucose, Range: span(15), Op: "<=", Value: Number{Value: 15, Negative: true}}},
		{"count_over_time(glucose) > 0", Agg{Func: "count_over_time", Metric: Glucose, Op: ">", Value: Number{}}},
		{"extrapolate(glucose[15m], 30m) < 70", Agg{Func: "extrapolate", Metric: Glucose, Range: span(15), Ahead: span(30), Op: "<", Value: Number{Value: 70}}},
		{"count_over_time(glucose_reading[10m] offset 5m) > 0", Agg{Func: "count_over_time", Metric: GlucoseReading, Range: span(10), Offset: span(5), Op: ">", Value: Number{Value: 0}}},
		{"last_over_time(glucose offset 5m) < 70", Agg{Func: "last_over_time", Metric: Glucose, Offset: span(5), Op: "<", Value: Number{Value: 70}}},
		{"sum_over_time(carbs[1h] offset $ago) > 0", Agg{Func: "sum_over_time", Metric: Carbs, Range: span(60), Offset: Span{Var: "ago"}, Op: ">", Value: Number{Value: 0}}},
		{"predict_linear(glucose[15m], $ahead) < $low", Agg{Func: "predict_linear", Metric: Glucose, Range: span(15), Ahead: Span{Var: "ahead"}, Op: "<", Value: Number{Var: "low"}}},
		{`max_over_time(battery{device="phone", kind="pump"}[1h]) < 20`, Agg{Func: "max_over_time", Metric: Battery,
			Labels: map[string]string{"device": "phone", "kind": "pump"}, Range: span(60), Op: "<", Value: Number{Value: 20}}},
		{"absent_over_time(glucose[20m])", Window{Of: glucose, Quant: None, Dir: Back, Span: span(20)}},
		// and, or, not and brackets: "and" joins before "or"
		{"no insulin", Not{Of: insulin}},
		{"not (carbs or insulin)", Not{Of: Or{carbs, insulin}}},
		{"not not carbs", Not{Of: Not{Of: carbs}}},
		{"carbs and insulin or glucose", Or{And{carbs, insulin}, glucose}},
		{"carbs or insulin and glucose", Or{carbs, And{insulin, glucose}}},
		{"carbs and (insulin or glucose)", And{carbs, Or{insulin, glucose}}},
		{"(carbs or insulin) and (glucose or no glucose for 15m)", And{Or{carbs, insulin}, Or{glucose, Window{Of: glucose, Quant: None, Dir: Back, Span: span(15)}}}},
		{"((carbs))", carbs},
		// Sequences
		{"insulin then carbs within 20m", Seq{First: insulin, Then: []Then{{Of: carbs, Within: span(20)}}}},
		{"insulin then carbs within 20m then glucose < 70 within 2h until glucose > 180 for 10m", Seq{First: insulin,
			Then:  []Then{{Of: carbs, Within: span(20)}, {Of: under70, Within: span(120)}},
			Until: Window{Of: over180, Quant: All, Dir: Back, Span: span(10)}}},
		{"(carbs and glucose) then (insulin or glucose) within 1h", Seq{First: And{carbs, glucose}, Then: []Then{{Of: Or{insulin, glucose}, Within: span(60)}}}},
		{"carbs and (insulin then glucose within 5m)", And{carbs, Seq{First: insulin, Then: []Then{{Of: glucose, Within: span(5)}}}}},
		{"insulin in last 5m then no carbs within 20m until (carbs or glucose)", Seq{First: Window{Of: insulin, Quant: Any, Dir: Back, Span: span(5)},
			Then: []Then{{Of: Not{Of: carbs}, Within: span(20)}}, Until: Or{carbs, glucose}}},
	}
	for _, tt := range tests {
		t.Run(tt.rule, func(t *testing.T) {
			got, err := Parse(tt.rule)
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
			again, err := Parse(got.String())
			require.NoError(t, err, got.String())
			require.Equal(t, tt.want, again, got.String())
		})
	}
	for _, rule := range append(append(Rules{}, SuggestionRules...), ChainRules...) {
		t.Run("catalog/"+rule.Name, func(t *testing.T) {
			again, err := Parse(rule.Query.String())
			require.NoError(t, err, rule.Query.String())
			require.Equal(t, rule.Query, again, rule.Query.String())
		})
	}
}

// A string that is not a rule is refused, with what is wrong with it and the character it is at, from 0
func TestAStringThatIsNotARuleIsRefused(t *testing.T) {
	tests := []struct {
		rule, message string
		at            int
	}{
		{"", `"" is not a metric`, 0},
		{"and", `"and" is not a metric`, 0},
		{"glucose <", `a number is expected, not ""`, 9},
		{"glucose < seventy", `a number is expected, not "seventy"`, 10},
		{"glucose << 70", `a number is expected, not "<"`, 9},
		{"glucose < 70 70", `"70" is not expected`, 13},
		{"glucose < 70 und carbs", `"und" is not expected`, 13},
		{"glucose < 70 and or carbs", `"or" is not a metric`, 17},
		{"glucose < 70 & carbs", `cannot read "& carbs"`, 13},
		{"glucose < 70; drop table x", `cannot read "; drop table x"`, 12},
		// Brackets
		{"(glucose < 70", `")" is expected, not ""`, 13},
		{"(glucose < 70 and carbs", `")" is expected, not ""`, 23},
		{"glucose < 70) and carbs", `")" is not expected`, 12},
		{"()", `")" is not a metric`, 1},
		{strings.Repeat("(", 30) + "carbs" + strings.Repeat(")", 30), "a rule's brackets are at most 20 deep", 20},
		// Windows and sequences
		{"glucose for", "a length of time is expected, as 20m", 11},
		{"glucose for 20", `a length of time is expected, as 20m, not "20"`, 12},
		{"glucose for 0m", `a length of time is expected, as 20m, not "0m"`, 12},
		{"glucose in 20m", `"last" or "next" is expected after "in", not "20m"`, 11},
		{"insulin then carbs", `"within" is expected, not ""`, 18},
		{"insulin then carbs within 20m until", `"" is not a metric`, 35},
		{"carbs" + strings.Repeat(" then carbs within 5m", 9), "a sequence has at most 8 steps", 171},
		{"possibly(glucose < 70", `")" is expected, not ""`, 21},
		{"glucose < 70 at glucose_reading", `"last" is expected, not "glucose_reading"`, 16},
		{"glucose < 70 at last 5m", `"5m" is not a metric`, 21},
		// Types
		{"glucose < $low::bgl", `"bgl" is not a type: use count, glucose, glucose_change, grams, hour, minutes, number, percent, rate, units`, 10},
		{"glucose < $low::", `"" is not a type: use count, glucose, glucose_change, grams, hour, minutes, number, percent, rate, units`, 10},
		{"glucose < 70 for $wait::glucose", `a length of time is in minutes, not "glucose"`, 17},
		{"glucose < 70 for $wait::", `a length of time is in minutes, not ""`, 17},
		// functions and labels
		{"missing glucose", `"glucose" is not expected`, 8}, // "missing" is no word of a rule: it reads as a metric
		{"no", `"" is not a metric`, 2},
		{"lowest(glucose[15m]) < 70", `"lowest" is not a function`, 0},
		{"sum_over_time(carbs[30m])", `an operator is expected after sum_over_time(...), not ""`, 25},
		{"predict_linear(glucose) < 70", "predict_linear needs a range, as glucose[15m]", 22},
		{"extrapolate(glucose) < 70", "extrapolate needs a range, as glucose[15m]", 19},
		{"predict_linear(glucose[15m]) < 70", `"," is expected, not ")"`, 27},
		{"absent_over_time(glucose)", "absent_over_time needs a range, as glucose[15m]", 24},
		{"delta(glucose[15m) < 0", `"]" is expected, not ")"`, 17},
		{"battery{device=phone} < 20", `a label's value is expected in quotes or as a variable, not "phone"`, 15},
		{"battery{device=$device::glucose} < 20", `a label's value is expected in quotes or as a variable, not "$device::glucose"`, 15},
		{`battery{device="phone" < 20`, `"}" is expected, not "<"`, 23},
		{`battery{"device"="phone"}`, `"\"device\"" is not a label`, 8},
		{`battery{device "phone"}`, `"=" is expected, not "\"phone\""`, 15},
		{strings.Repeat("carbs and ", 200) + "carbs", "a rule is at most 1000 characters", 1000},
	}
	for _, tt := range tests {
		t.Run(tt.rule, func(t *testing.T) {
			_, err := Parse(tt.rule)
			var syntax *SyntaxError
			require.ErrorAs(t, err, &syntax)
			require.Equal(t, tt.message, syntax.Message)
			require.Equal(t, tt.at, syntax.At)
			// The error counts from 1, as a person does
			require.Equal(t, fmt.Sprintf("%s (at character %d)", tt.message, tt.at+1), err.Error())
		})
	}
	require.Panics(t, func() { MustRules("bad", "glucose <") })
}
