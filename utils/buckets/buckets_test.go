package buckets

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

var noon = time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)

// series is 6 hours of buckets up to and after a time, timed by it
func series(at time.Time) *Series {
	return New(at.Add(-6*time.Hour), at.Add(time.Hour), at, time.UTC)
}

func minutes(n int) time.Duration { return time.Duration(n) * time.Minute }

// A series is timed by a reading: the reading is in the middle of its 1 minute bucket, never at the edge of one
func TestSeriesIsTimedByAReading(t *testing.T) {
	s := series(noon)
	i := s.Index(noon)
	require.Equal(t, noon.Add(-30*time.Second), s.Time(i))
	require.Equal(t, i, s.Index(noon.Add(20*time.Second)))
	require.Equal(t, i, s.Index(noon.Add(-20*time.Second)))
	require.Equal(t, i+1, s.Index(noon.Add(40*time.Second)))
	require.Equal(t, i-1, s.Index(noon.Add(-40*time.Second)))
	require.Equal(t, i+5, s.Index(noon.Add(5*time.Minute)))
	require.Equal(t, -1, s.Index(noon.Add(-7*time.Hour)))
	require.Equal(t, -1, s.Index(noon.Add(2*time.Hour)))
	require.Equal(t, s.Time(0), s.From())
	require.Equal(t, s.Time(s.Len()), s.To())
	// A time outside it is ignored, and a series is never more than MaxBuckets
	s.Set(Glucose, noon.Add(-7*time.Hour), 100)
	require.False(t, isNow(t, s, Agg{Func: "count_over_time", Metric: Glucose, Op: ">", Value: Number{}}, nil))
	require.Equal(t, MaxBuckets, New(noon.AddDate(-1, 0, 0), noon, noon, time.UTC).Len())
	require.Equal(t, 0, New(noon, noon.Add(-time.Hour), noon, time.UTC).Len())
}

// A rule's string and its structs are the same rule: the string parses to the structs, and the structs' string
// parses back to them
func TestARuleIsAStringOrStructs(t *testing.T) {
	glucose, insulin, carbs := Is{Metric: Glucose}, Is{Metric: Insulin}, Is{Metric: Carbs}
	tests := map[string]Query{
		"carbs":                 carbs,
		"glucose < 70":          Is{Metric: Glucose, Op: "<", Value: Number{Value: 70}},
		"glucose >= $low":       Is{Metric: Glucose, Op: ">=", Value: Number{Var: "low"}},
		"no glucose for 20m":    Window{Of: glucose, Quant: None, Dir: Back, Span: Span{Length: minutes(20)}},
		"glucose > 180 for 2h":  Window{Of: Is{Metric: Glucose, Op: ">", Value: Number{Value: 180}}, Quant: All, Dir: Back, Span: Span{Length: 2 * time.Hour}},
		"insulin in last 30m":   Window{Of: insulin, Quant: Any, Dir: Back, Span: Span{Length: minutes(30)}},
		"carbs in next $window": Window{Of: carbs, Quant: Any, Dir: Next, Span: Span{Var: "window"}},
		"no insulin within 30m": Window{Of: insulin, Quant: None, Dir: Around, Span: Span{Length: minutes(30)}},
		"no insulin":            Not{Of: insulin},
		"missing glucose":       Missing{Metric: Glucose},
		`carbs and missing battery{device="phone"}`:   And{carbs, Missing{Metric: Battery, Labels: map[string]string{"device": "phone"}}},
		"not (carbs or insulin)":                      Not{Of: Or{carbs, insulin}},
		"delta(glucose[15m]) <= -15":                  Agg{Func: "delta", Metric: Glucose, Range: Span{Length: minutes(15)}, Op: "<=", Value: Number{Value: 15, Negative: true}},
		"predict_linear(glucose[15m], $ahead) < $low": Agg{Func: "predict_linear", Metric: Glucose, Range: Span{Length: minutes(15)}, Ahead: Span{Var: "ahead"}, Op: "<", Value: Number{Var: "low"}},
		// A metric with labels, as Prometheus writes one
		`battery{device="phone"} < 20`: Is{Metric: Battery, Labels: map[string]string{"device": "phone"}, Op: "<", Value: Number{Value: 20}},
		`max_over_time(battery{device="phone", kind="pump"}[1h]) < 20`: Agg{Func: "max_over_time", Metric: Battery, Labels: map[string]string{"device": "phone", "kind": "pump"},
			Range: Span{Length: time.Hour}, Op: "<", Value: Number{Value: 20}},
		"count_over_time(glucose) > 0": Agg{Func: "count_over_time", Metric: Glucose, Op: ">", Value: Number{}},
		// "then" is a rule and the next within a time after it
		"insulin then carbs within 20m": Seq{First: insulin, Then: []Then{{Of: carbs, Within: Span{Length: minutes(20)}}}},
		"insulin then carbs within 20m then glucose < 70 within 2h until glucose > 180 for 10m": Seq{First: insulin, Then: []Then{{Of: carbs, Within: Span{Length: minutes(20)}},
			{Of: Is{Metric: Glucose, Op: "<", Value: Number{Value: 70}}, Within: Span{Length: 2 * time.Hour}}},
			Until: Window{Of: Is{Metric: Glucose, Op: ">", Value: Number{Value: 180}}, Quant: All, Dir: Back, Span: Span{Length: minutes(10)}}},
		"(carbs and glucose) then (insulin or glucose) within 1h": Seq{First: And{carbs, glucose}, Then: []Then{{Of: Or{insulin, glucose}, Within: Span{Length: time.Hour}}}},
		"carbs and (insulin then glucose within 5m)":              And{carbs, Seq{First: insulin, Then: []Then{{Of: glucose, Within: Span{Length: minutes(5)}}}}},
		"insulin in last 5m then no carbs within 20m until (carbs or glucose)": Seq{First: Window{Of: insulin, Quant: Any, Dir: Back, Span: Span{Length: minutes(5)}}, Then: []Then{
			{Of: Not{Of: carbs}, Within: Span{Length: minutes(20)}}}, Until: Or{carbs, glucose}},
		"carbs and insulin or glucose":   Or{And{carbs, insulin}, glucose},
		"carbs and (insulin or glucose)": And{carbs, Or{insulin, glucose}},
		"(carbs and insulin) within 15m": Window{Of: And{carbs, insulin}, Quant: Any, Dir: Around, Span: Span{Length: minutes(15)}},
	}
	for text, want := range tests {
		got, err := Parse(text)
		require.NoError(t, err, text)
		require.Equal(t, want, got, text)
		again, err := Parse(got.String())
		require.NoError(t, err, got.String())
		require.Equal(t, want, again, got.String())
	}
	// Prometheus's way to say that a metric has no value in a range is the same rule as "no ... for"
	absent, err := Parse("absent_over_time(glucose[20m])")
	require.NoError(t, err)
	require.Equal(t, tests["no glucose for 20m"], absent)
	for _, rule := range append(append(append(Rules{}, AlarmRules...), SuggestionRules...), ChainRules...) {
		again, err := Parse(rule.Query.String())
		require.NoError(t, err, rule.Query.String())
		require.Equal(t, rule.Query, again, rule.Query.String())
	}
}

// A string that is not a rule is refused, with what is wrong with it
func TestAStringThatIsNotARuleIsRefused(t *testing.T) {
	for text, want := range map[string]string{
		"":                          "is not a metric",
		"glucose <":                 "a number is expected",
		"glucose < seventy":         "a number is expected",
		"missing":                   "is not a metric",
		"missing (glucose)":         "is not a metric",
		"lowest(glucose[15m]) < 70": `"lowest" is not a function`,
		"glucose for":               "a length of time is expected",
		"glucose for 20":            "a length of time is expected",
		"glucose in 20m":            `"last" or "next" is expected`,
		"insulin then carbs":        `"within" is expected`,
		"carbs" + strings.Repeat(" then carbs within 5m", 9):        "a sequence has at most 8 steps",
		"insulin then carbs within 20m until":                       "is not a metric",
		"(glucose < 70":                                             `")" is expected`,
		"glucose < 70 70":                                           "is not expected",
		"and":                                                       "is not a metric",
		"sum_over_time(carbs[30m])":                                 "an operator is expected",
		"predict_linear(glucose) < 70":                              "predict_linear needs a range",
		"predict_linear(glucose[15m]) < 70":                         `"," is expected`,
		"absent_over_time(glucose)":                                 "absent_over_time needs a range",
		"delta(glucose[15m) < 0":                                    `"]" is expected`,
		"battery{device=phone} < 20":                                "a label's value is expected in quotes",
		`battery{device="phone" < 20`:                               `"}" is expected`,
		`battery{"device"="phone"}`:                                 "is not a label",
		`battery{device "phone"}`:                                   `"=" is expected`,
		"glucose < 70; drop table x":                                "cannot read",
		strings.Repeat("(", 30) + "carbs" + strings.Repeat(")", 30): "brackets are at most",
		strings.Repeat("carbs and ", 200) + "carbs":                 "at most 1000 characters",
	} {
		_, err := Parse(text)
		require.ErrorContains(t, err, want, text)
	}
	require.Panics(t, func() { MustRules("bad", "glucose <") })
}

// Each part of a rule asks what it says of the buckets
func TestWhatARuleAsks(t *testing.T) {
	s := series(noon)
	// Readings each 5 minutes for an hour, rising 100 to 155 and then none, 20 g of carbs at noon, 3 U 10 minutes
	// before and 1 U 40 minutes after
	for i := 0; i < 12; i++ {
		s.Set(Glucose, noon.Add(minutes(5*i-55)), float64(100+5*i))
	}
	s.Add(Carbs, noon, 12)
	s.Add(Carbs, noon.Add(20*time.Second), 8)
	s.Add(Insulin, noon.Add(minutes(-10)), 3)
	s.Add(Insulin, noon.Add(minutes(40)), 1)
	vars := Vars{"high": 150, "wait": 20}
	for text, want := range map[string]bool{
		"carbs":                                   true,
		"carbs = 20":                              true, // the events of a bucket are added
		"insulin":                                 false,
		"insulin in last 10m":                     true,
		"insulin in last 5m":                      false,
		"insulin in next 40m":                     true,
		"insulin in next 30m":                     false,
		"insulin within 10m":                      true,
		"no insulin within 5m":                    true,
		"no insulin within 10m":                   false,
		"insulin >= 3 in last 15m":                true,
		"glucose = 155":                           true,
		"glucose > $high":                         true,
		"glucose > 100 for 50m":                   true,
		"glucose > 100 for 55m":                   false, // the reading 55 minutes before is 100
		"glucose > 0 for 5h":                      false, // the first hours have no readings
		"glucose > 0 for 30h":                     false, // the series does not go back that far
		"delta(glucose[15m]) = 15":                true,
		"delta(glucose[$wait]) >= 20":             true,
		"predict_linear(glucose[15m], 30m) = 185": true,
		"min_over_time(glucose[30m]) = 125":       true,
		"max_over_time(glucose) = 155":            true,
		"avg_over_time(glucose[5m]) = 152.5":      true,
		"sum_over_time(insulin[1h]) = 3":          true,
		"sum_over_time(insulin) = 3":              true,
		"count_over_time(glucose[1h]) = 12":       true,
		"last_over_time(insulin) = 3":             true,
		"absent_over_time(insulin[5m])":           true,
		"absent_over_time(insulin[10m])":          false,
		"predict_linear(insulin[1h], 30m) > 0":    false, // one value has no line
		"hour = 12":                               true,
		"cob > 0":                                 false, // a state with no value is not known to be more than a number
		"not cob > 0":                             false, // nor is it not: a state with no value is not known
		"missing cob":                             true,
		"missing glucose":                         false,
		"missing carbs":                           false,
		"missing insulin":                         true,
		"min_over_time(cob) < 5":                  false,
		"sum_over_time(cob) = 0":                  true,  // a sum and a count of no values are 0
		"insulin then carbs within 10m":           false, // asked at the carbs, not at the dose
	} {
		query, err := Parse(text)
		require.NoError(t, err, text)
		require.Equal(t, want, isAt(t, s, query, noon, vars), text)
	}
	then, _ := Parse("insulin then carbs within 10m")
	require.Equal(t, []time.Time{s.Time(s.Index(noon.Add(minutes(-10))))}, where(t, s, then, nil))
	// A reading is glucose for 15 minutes after it, and no longer: then the bucket has no glucose
	held, _ := Parse("glucose = 155")
	require.True(t, isAt(t, s, held, noon.Add(minutes(15)), nil))
	require.False(t, isAt(t, s, held, noon.Add(minutes(20)), nil))
	silent, _ := Parse("no glucose for 20m")
	require.False(t, isAt(t, s, silent, noon.Add(minutes(20)), nil))
	require.True(t, isAt(t, s, silent, noon.Add(minutes(25)), nil))
	require.True(t, isNow(t, s, silent, nil))
	newest, ok := s.Newest(Glucose)
	require.True(t, ok)
	require.Equal(t, s.Time(s.Index(noon)), newest)
	_, ok = s.Newest(COB)
	require.False(t, ok)
	require.False(t, isAt(t, s, held, noon.Add(-10*time.Hour), nil))
}

// A metric with labels is one name of several things, as each device's battery. A rule that names a label asks of
// the metrics that have it; one that names none is true if it is of any; and a rule of several metrics of one
// device is asked of the series With the device.
func TestMetricsWithLabels(t *testing.T) {
	s := series(noon)
	s.Set(Battery, noon, 15, "device", "phone")
	s.Set(Charging, noon, 1, "device", "phone")
	s.Set(Battery, noon, 80, "device", "pump")
	s.Set(Charging, noon, 0, "device", "pump")
	s.Set(Glucose, noon, 100)
	require.Equal(t, []string{"phone", "pump"}, s.Values("device"))
	require.Empty(t, s.Values("site"))
	for text, want := range map[string]bool{
		`battery{device="phone"} < 20`:                   true,
		`battery{device="pump"} < 20`:                    false,
		`battery{device="watch"} < 20`:                   false,
		"battery < 20":                                   true, // of any device
		"battery > 50":                                   true,
		`min_over_time(battery{device="pump"}[1h]) = 80`: true,
		"min_over_time(battery[1h]) = 15":                true,
		// Of any device, this joins the phone's battery with the pump's charging
		"battery < 20 and charging = 0": true,
	} {
		query, err := Parse(text)
		require.NoError(t, err, text)
		require.Equal(t, want, isAt(t, s, query, noon, nil), text)
	}
	low, _ := Parse("battery < 20 and charging = 0 and glucose = 100")
	require.False(t, isAt(t, s.With("device", "phone"), low, noon, nil), "the phone charges")
	require.False(t, isAt(t, s.With("device", "pump"), low, noon, nil), "the pump is not low")
	s.Set(Charging, noon, 0, "device", "phone")
	require.True(t, isAt(t, s.With("device", "phone"), low, noon, nil), "glucose has no device, so is every device's")
	require.False(t, isAt(t, s.With("device", "phone").With("kind", "x").With("device", "pump"), low, noon, nil))
	at, ok := s.Newest(Battery)
	require.True(t, ok)
	require.Equal(t, s.Time(s.Index(noon)), at)
}

// A sequence is its steps in their order, each within its time of the one before, with no bucket between the
// first and the last that its until is true of; and a match says when each step was
func TestASequenceOfSteps(t *testing.T) {
	s := New(noon.Add(-time.Hour), noon.Add(9*time.Hour), noon, time.UTC)
	at := func(minute int) time.Time { return s.Time(s.Index(noon.Add(minutes(minute)))) }
	// A dose against a high at noon and at 3 hours, carbs against a low 100 and 110 minutes after the first, and
	// glucose under 70 at 90 minutes, and again 4 hours after the second dose
	s.Add(Insulin, noon, 2, "reason", "high")
	s.Add(Insulin, noon.Add(minutes(180)), 1, "reason", "high")
	s.Add(Carbs, noon.Add(minutes(100)), 15, "reason", "low")
	s.Add(Carbs, noon.Add(minutes(110)), 10, "reason", "low")
	s.Set(Glucose, noon.Add(minutes(90)), 62)
	s.Set(Glucose, noon.Add(minutes(420)), 65)
	tests := map[string][]Match{
		// The intervention that led to another: each dose against a high with the low's carbs after it
		`insulin{reason="high"} then carbs{reason="low"} within 6h`: {{at(0), []time.Time{at(0), at(100)}}},
		`insulin{reason="high"} then carbs{reason="low"} within 1h`: nil,
		// Three steps: the low, the carbs for it, and more carbs. The first carbs are too soon for a third step in
		// their own bucket to be other carbs, so the second carbs are the last step.
		"insulin then glucose < 70 within 2h then carbs within 15m": {{at(0), []time.Time{at(0), at(90), at(100)}}},
		// A step can be in the bucket of the step before it
		"carbs then carbs within 5m": {{at(100), []time.Time{at(100), at(100)}}, {at(110), []time.Time{at(110), at(110)}}},
		// The earliest bucket of a step that leads on is taken: the second carbs, as glucose is not low after the
		// first within 5 hours and 10 minutes of them
		"insulin then carbs within 2h then glucose = 65 within 310m": {{at(0), []time.Time{at(0), at(110), at(420)}}},
		// Until: glucose under 70 is between the first dose and the carbs, but not between the low and the carbs. The
		// first dose has a low before its carbs, so "until carbs" does not stop it.
		"insulin then carbs within 6h until glucose < 70": nil,

		"insulin then glucose < 70 within 8h until carbs": {{at(0), []time.Time{at(0), at(90)}}, {at(180), []time.Time{at(180), at(420)}}},
		"insulin then glucose = 65 within 8h until carbs": {{at(180), []time.Time{at(180), at(420)}}}, // the first dose has carbs before it
		// A rule that is not a sequence has one step, its bucket
		"carbs >= 15": {{at(100), []time.Time{at(100)}}},
	}
	for text, want := range tests {
		query, err := Parse(text)
		require.NoError(t, err, text)
		require.Equal(t, want, matchesOf(t, s, query, nil), text)
		var times []time.Time
		for _, match := range want {
			times = append(times, match.At)
		}
		require.Equal(t, times, where(t, s, query, nil), text)
	}
	require.False(t, isAt(t, s, Seq{}, noon, nil))
	// A reading is glucose for 15 minutes, so the low is the first step of a sequence for each of those minutes:
	// the carbs at 100 minutes follow the first 11, and those at 110 the rest
	low, err := Parse("glucose < 70 then carbs within 1h until insulin")
	require.NoError(t, err)
	matches := matchesOf(t, s, low, nil)
	require.Len(t, matches, 16)
	require.Equal(t, Match{at(90), []time.Time{at(90), at(100)}}, matches[0])
	require.Equal(t, Match{at(100), []time.Time{at(100), at(100)}}, matches[10])
	require.Equal(t, Match{at(101), []time.Time{at(101), at(110)}}, matches[11])
	require.Equal(t, Match{at(105), []time.Time{at(105), at(110)}}, matches[15])
}
