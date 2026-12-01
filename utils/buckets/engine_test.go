package buckets

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func ask(t *testing.T, s *Series, text string, at time.Time, vars Vars) Answer {
	query, err := Parse(text)
	require.NoError(t, err, text)
	answer, err := s.Ask(query, at, vars)
	require.NoError(t, err, text)
	return answer
}

// A rule is not true or false by a value that is not there: a state with no value is unknown, an event with none
// is not there, and rules join in Kleene's logic. An unknown answer names the metrics it is unknown by.
func TestAnAnswerCanBeUnknown(t *testing.T) {
	s := series(noon)
	// Carbs at noon and nothing else: no reading, no loop's report, no dose
	s.Add(Carbs, noon, 15)
	no := []string(nil)
	for text, want := range map[string]Answer{
		"glucose < 70":                                 {Unknown, []string{Glucose}},
		"not glucose < 70":                             {Unknown, []string{Glucose}},
		"missing glucose":                              {True, no},
		"not missing glucose":                          {False, no},
		"carbs <= 20":                                  {True, no},
		"insulin > 2":                                  {False, no}, // an event with no value is not there
		"glucose":                                      {False, no}, // no reading came in the bucket: that is known
		"glucose < 70 or carbs":                        {True, no},
		"glucose < 70 or insulin":                      {Unknown, []string{Glucose}},
		"glucose < 70 and insulin":                     {False, no},
		"glucose < 70 and carbs":                       {Unknown, []string{Glucose}},
		"glucose < 70 and cob > 1":                     {Unknown, []string{COB, Glucose}},
		"carbs and (cob > 1 or insulin)":               {Unknown, []string{COB}},
		"carbs and (missing glucose or glucose >= 70)": {True, no},
		"count_over_time(glucose) > 0":                 {False, no}, // a count of no values is 0
		"sum_over_time(insulin[2h]) = 0":               {True, no},
		"max_over_time(carbs[2h]) > 50":                {False, no},
		"max_over_time(insulin[2h]) > 5":               {False, no},
		"max_over_time(glucose[2h]) > 50":              {Unknown, []string{Glucose}},
		"delta(glucose[15m]) < 0":                      {Unknown, []string{Glucose}},
		// A window is unknown unless a bucket decides it
		"glucose > 180 for 30m":          {Unknown, []string{Glucose}},
		"glucose > 180 in last 30m":      {Unknown, []string{Glucose}},
		"no glucose > 180 for 30m":       {Unknown, []string{Glucose}},
		"carbs for 30m":                  {False, no},
		"carbs in last 30m":              {True, no},
		"no carbs for 30m":               {False, no},
		"carbs > 0 for 30h":              {False, no},   // a bucket with no carbs decides it
		"hour >= 0 for 30h":              {Unknown, no}, // the series does not go back 30 hours
		"absent_over_time(glucose[20m])": {True, no},
		// A sequence is unknown when a step that is unknown could have been its next
		"carbs then glucose < 70 within 30m":            {Unknown, []string{Glucose}},
		"carbs then insulin within 30m":                 {False, no},
		"insulin then glucose < 70 within 30m":          {False, no},
		"carbs then carbs within 5m until glucose < 70": {True, no},
	} {
		require.Equal(t, want, ask(t, s, text, noon, nil), text)
	}
	// A reading makes glucose known, for the Hold after it
	s.Set(Glucose, noon.Add(-5*time.Minute), 65)
	require.Equal(t, Answer{Truth: True}, ask(t, s, "glucose < 70 and carbs", noon, nil))
	require.Equal(t, Answer{Truth: False}, ask(t, s, "glucose > 180 for 30m", noon, nil))
	require.Equal(t, Answer{Unknown, []string{Glucose}}, ask(t, s, "glucose < 70", noon.Add(20*time.Minute), nil))
	// A time the series does not have is unknown by everything the rule reads
	require.Equal(t, Answer{Unknown, []string{Carbs, Glucose}}, ask(t, s, "glucose < 70 and carbs", noon.Add(-10*time.Hour), nil))
	require.Equal(t, "unknown", Unknown.String())
	// The first rule that is true is the bucket's: one that is unknown is passed over
	rules := MustRules("low", "carbs and cob < 5", "carbs", "carbs")
	require.Equal(t, "carbs", first(t, rules, s, noon, nil))
	// A metric the schema does not have is an event
	s.Schema = Schema{}
	require.Equal(t, Answer{Truth: False}, ask(t, s, "cob > 1", noon, nil))
}

// A rule says which metrics it reads and how far from its bucket, so a check loads only those, of only that time
func TestWhatARuleReads(t *testing.T) {
	tests := []struct {
		rule        string
		metrics     []string
		back, ahead time.Duration
	}{
		{"carbs", []string{Carbs}, 0, 0},
		{"hour < 6", nil, 0, 0},
		{"glucose < 70", []string{Glucose}, Hold, 0},
		{"missing glucose", []string{Glucose}, Hold, 0},
		{"glucose < $low for $minutes", []string{Glucose}, Hold + 20*time.Minute, 0},
		{"no insulin within 30m", []string{Insulin}, 30 * time.Minute, 30 * time.Minute},
		{"carbs in next 30m", []string{Carbs}, 0, 30 * time.Minute},
		{"delta(glucose[15m]) < 0 and predict_linear(glucose[30m], 2h) < 70", []string{Glucose}, 30 * time.Minute, 0},
		{"count_over_time(glucose) > 0 and absent_over_time(glucose[20m])", []string{Glucose}, Whole, 0},
		{"not (carbs or cob >= 10)", []string{Carbs, COB}, Hold, 0},
		{"insulin then carbs within 20m then glucose < 70 within 2h until cob > 5 in last 1h", []string{Carbs, COB, Glucose, Insulin}, Hold + time.Hour, 140 * time.Minute},
		{"(count_over_time(carbs) > 1) for 1h", []string{Carbs}, Whole, 0},
	}
	for _, tt := range tests {
		query, err := Parse(tt.rule)
		require.NoError(t, err, tt.rule)
		require.Equal(t, tt.metrics, Metrics(query), tt.rule)
		back, ahead, err := Reach(query, Vars{"low": 70, "minutes": 20})
		require.NoError(t, err, tt.rule)
		require.Equal(t, tt.back, back, tt.rule)
		require.Equal(t, tt.ahead, ahead, tt.rule)
	}
}

// A metric is loaded by its function the first time a rule asks of it, once, and not at all if none does: a rule
// that an event decides does not load the metrics after it
func TestAMetricIsLoadedOnlyWhenARuleReadsIt(t *testing.T) {
	s, runs := series(noon), map[string]int{}
	load := func(metric string, fill func()) {
		s.Load(metric, func(loading *Series) error {
			require.Equal(t, s.From(), loading.From())
			runs[metric]++
			fill()
			return nil
		})
	}
	load(Glucose, func() { s.Set(Glucose, noon, 62) })
	load(Carbs, func() { s.Add(Carbs, noon, 15) })
	load(Insulin, func() { s.Add(Insulin, noon.Add(-10*time.Minute), 2) })
	s.Load(COB, func(*Series) error { return errors.New("the database is closed") })
	require.Empty(t, s.Loaded())

	// No carbs an hour before noon: the carbs decide the rule, and the doses are not read
	meal, err := Parse("carbs and insulin in last 30m")
	require.NoError(t, err)
	require.False(t, isAt(t, s, meal, noon.Add(-time.Hour), nil))
	require.Equal(t, []string{Carbs}, s.Loaded())
	// Carbs at noon: now the doses are read, once, and the carbs not again
	require.True(t, isAt(t, s, meal, noon, nil))
	require.True(t, isAt(t, s, meal, noon, nil))
	require.Equal(t, []string{Carbs, Insulin}, s.Loaded())
	require.Equal(t, map[string]int{Carbs: 1, Insulin: 1}, runs)
	// Glucose is read only by a rule of it, and the hour reads nothing
	require.True(t, isAt(t, s, Is{Metric: Hour, Op: "=", Value: Number{Value: 12}}, noon, nil))
	require.Equal(t, 0, runs[Glucose])
	require.True(t, isAt(t, s, Is{Metric: Glucose, Op: "<", Value: Number{Value: 70}}, noon, nil))
	require.Equal(t, 1, runs[Glucose])
	// A loader that fails is the error of the rule that read its metric, whose answer is unknown, and of every rule
	// asked after: an answer from data that could not be read is not an answer
	answer, err := s.Ask(Is{Metric: COB, Op: ">=", Value: Number{Value: 10}}, noon, nil)
	require.EqualError(t, err, "the database is closed")
	require.Equal(t, Answer{Unknown, []string{COB}}, answer)
	is, err := s.At(meal, noon, nil)
	require.EqualError(t, err, "the database is closed")
	require.False(t, is)
	require.Equal(t, []string{Carbs, Insulin, Glucose, COB}, s.Loaded())

	// The devices of a label are those of every metric, so asking for them loads every one
	devices := series(noon)
	devices.Load(Battery, func(s *Series) error { s.Set(Battery, noon, 15, "device", "phone"); return nil })
	devices.Load(Status, func(s *Series) error { s.Set(Status, noon, 1, "device", "pump"); return nil })
	require.Equal(t, []string{"phone", "pump"}, devices.Values("device"))
	require.Equal(t, []string{Battery, Status}, devices.Loaded())
	at, ok := devices.Newest(Battery)
	require.True(t, ok)
	require.Equal(t, devices.Time(devices.Index(noon)), at)
}

// A rule a person wrote is checked, and each thing wrong with it is said with where it is
func TestARuleAPersonWroteIsChecked(t *testing.T) {
	check := Check{Metrics: Catalog, Vars: []string{"low", "high"}, MaxSpan: 24 * time.Hour}
	tests := []struct {
		rule   string
		issues []Issue
	}{
		{"glucose < $low for 15m and (carbs or insulin in last 30m)", nil},
		{"hour < 6 and missing glucose and battery{device=\"phone\"} < 20", nil},
		// A string that is not a rule: where it stops being one
		{"glucose < ", []Issue{{"syntax", `a number is expected, not ""`, 10, ""}}},
		{"glucose << 70", []Issue{{"syntax", `a number is expected, not "<"`, 9, "<"}}},
		{"(glucose < 70 and carbs", []Issue{{"syntax", `")" is expected, not ""`, 23, ""}}},
		{"glucose < 70) and carbs", []Issue{{"syntax", `")" is not expected`, 12, ")"}}},
		{"glucose < 70 und carbs", []Issue{{"syntax", `"und" is not expected`, 13, "und"}}},
		{"glucose < 70 and or carbs", []Issue{{"syntax", `"or" is not a metric`, 17, "or"}}},
		{"glucose < 70 for 15", []Issue{{"syntax", `a length of time is expected, as 20m, not "15"`, 17, "15"}}},
		{"glucose < 70 & carbs", []Issue{{"syntax", `cannot read "& carbs"`, 13, "& carbs"}}},
		{"lowest(glucose[15m]) < 70", []Issue{{"unknown_function", `"lowest" is not a function`, 0, "lowest"}}},
		{"delta(glucose[0.5m]) < 0", []Issue{{"never_known", "delta needs 2 values, and a range of 0m has 1", 0, "delta"}}},
		// A rule that reads, with every metric, variable and time that is wrong
		{"glucos < $lo and carb > 20 for 2d", []Issue{
			{"unknown_metric", `"glucos" is not a metric: use battery, carbs, charging, cob, glucose, hour, insulin, intervention, site_change, status`, 0, "glucos"},
			{"unknown_variable", "$lo is not a variable: use $high, $low", 9, "$lo"},
			{"unknown_metric", `"carb" is not a metric: use battery, carbs, charging, cob, glucose, hour, insulin, intervention, site_change, status`, 17, "carb"},
			{"span_too_long", "48h is too long: a rule looks at most 24h", 31, "2d"},
		}},
		{"missing glucos or delta(bg[$mins]) < -$drop then carbs within $wait", []Issue{
			{"unknown_metric", `"glucos" is not a metric: use battery, carbs, charging, cob, glucose, hour, insulin, intervention, site_change, status`, 8, "glucos"},
			{"unknown_metric", `"bg" is not a metric: use battery, carbs, charging, cob, glucose, hour, insulin, intervention, site_change, status`, 24, "bg"},
			{"unknown_variable", "$mins is not a variable: use $high, $low", 27, "$mins"},
			{"unknown_variable", "$drop is not a variable: use $high, $low", 38, "$drop"},
			{"unknown_variable", "$wait is not a variable: use $high, $low", 62, "$wait"},
		}},
	}
	for _, tt := range tests {
		query, issues := Validate(tt.rule, check)
		require.Equal(t, tt.issues, issues, tt.rule)
		require.Equal(t, tt.issues == nil, query != nil, tt.rule)
	}
	// A rule a person wrote is also bounded: a function needs a range, and a rule cannot cost too much to ask
	bounded := Check{Metrics: Catalog, Vars: []string{"low", "minutes"}, MaxSpan: 24 * time.Hour, MaxCost: 10_000}
	for rule, codes := range map[string][]string{
		"glucose < $low for $minutes":                              nil, // 1441 at the longest
		"count_over_time(glucose[1h]) > 0":                         nil,
		"count_over_time(glucose) > 0":                             {"no_range"},
		"(glucose > 180 for 24h) for 24h":                          {"too_costly"},
		"(glucose > 180 within 3h) for 3h":                         {"too_costly"},
		"carbs then insulin within 2h then glucose < 70 within 2h": nil,
		"(carbs in last 6h) then (insulin in last 6h) within 6h":   {"too_costly"},
	} {
		_, issues := Validate(rule, bounded)
		var got []string
		for _, issue := range issues {
			got = append(got, issue.Code)
		}
		require.Equal(t, codes, got, rule)
	}
	for rule, cost := range map[string]int{
		"carbs":                                              1,
		"not glucose < 70":                                   1,
		"glucose < 70 for 30m":                               31,
		"no insulin within 30m":                              61,
		"delta(glucose[15m]) < 0":                            16,
		"count_over_time(glucose) > 0":                       1441,
		"glucose < $low for $minutes":                        11,
		"glucose < $low for $other":                          1441,
		"carbs and (insulin in last 30m or missing glucose)": 33,
		"(glucose > 180 for 24h) for 24h":                    1441 * 1441,
		"carbs then insulin within 20m then glucose < 70 within 2h until cob > 5": 1 + 21 + 141 + 141,
	} {
		query, err := Parse(rule)
		require.NoError(t, err, rule)
		require.Equal(t, cost, Cost(query, Vars{"low": 70, "minutes": 10}, 24*time.Hour), rule)
	}

	// With nothing to check against, only what is not a rule is wrong
	query, issues := Validate("glucos < $lo for 90d", Check{})
	require.Nil(t, issues)
	require.NotNil(t, query)
	// An error says where, counting from 1 as a person does
	_, err := Parse("glucose < 70 und carbs")
	require.EqualError(t, err, `"und" is not expected (at character 14)`)
	var syntax *SyntaxError
	require.ErrorAs(t, err, &syntax)
	require.Equal(t, 13, syntax.At)
}

// A rule is replayed over the history a series holds: when it was true, and what a change to it, or to the settings
// its variables are, would have changed
func TestARuleIsReplayedOverHistory(t *testing.T) {
	s := New(noon.Add(-time.Hour), noon.Add(4*time.Hour), noon, time.UTC)
	at := func(minute int) time.Time { return s.Time(s.Index(noon.Add(minutes(minute)))) }
	// Readings each 5 minutes for 3 hours: 100, down to 60 at 1 hour, 76 from 80 minutes, and none after 2 hours
	for minute := 0; minute <= 120; minute += 5 {
		mgdl := 100.0
		switch {
		case minute >= 40 && minute < 60:
			mgdl = 72
		case minute >= 60 && minute < 80:
			mgdl = 60
		case minute >= 80:
			mgdl = 76
		}
		s.Set(Glucose, noon.Add(minutes(minute)), mgdl)
	}
	low, err := Parse("glucose < $low for 10m")
	require.NoError(t, err)
	// With a low of 70: under it from 60 minutes, so for 10 minutes from 70, until the reading of 76 at 80
	require.Equal(t, []Period{{at(70), at(80)}}, periods(t, s, low, Vars{"low": 70}))
	// A low of 75 would have been active 20 minutes sooner
	require.Equal(t, []Period{{at(50), at(80)}}, periods(t, s, low, Vars{"low": 75}))
	require.Equal(t, []Change{{Period{at(50), at(70)}, False, True}}, changes(t, s, low, Vars{"low": 70}, low, Vars{"low": 75}))
	// A low of 80 is also active to the last reading and the 15 minutes it is held. For the 10 minutes after that it
	// is not known, where a low of 70 is known not to be active by the readings of 76; then neither is known.
	require.Equal(t, []Change{{Period{at(50), at(70)}, False, True}, {Period{at(80), at(136)}, False, True}, {Period{at(136), at(146)}, False, Unknown}},
		changes(t, s, low, Vars{"low": 70}, low, Vars{"low": 80}))
	// A change of the rule: 20 minutes for 10 is never active here
	longer, err := Parse("glucose < $low for 20m")
	require.NoError(t, err)
	require.Contains(t, changes(t, s, low, Vars{"low": 70}, longer, Vars{"low": 70}), Change{Period{at(70), at(80)}, True, False})
	require.Empty(t, changes(t, s, low, Vars{"low": 70}, low, Vars{"low": 70}))
	require.Empty(t, periods(t, s, longer, Vars{"low": 50}))

	// Rules at the times of records: the carbs eaten at 50 minutes, while glucose is 72 and falling, prevent a low
	// with a low of 70 and treat one with a low of 75
	s.Add(Carbs, noon.Add(minutes(50)), 15)
	s.Add(Carbs, noon.Add(minutes(65)), 15)
	s.Add(Carbs, noon.Add(minutes(100)), 15)
	records := []time.Time{noon.Add(minutes(50)), noon.Add(minutes(65)), noon.Add(minutes(100))}
	before, after := Vars{"low": 70, "high": 180, "near_low": 71}, Vars{"low": 75, "high": 180, "near_low": 76}
	require.Equal(t, "prevent-low", first(t, SuggestionRules, s, records[0], before))
	require.Equal(t, []Renamed{{records[0], "prevent-low", "low"}}, renames(t, SuggestionRules, s, records, before, SuggestionRules, after))
	// A change of the rules: carbs under 75 are always "low"
	changed := append(MustRules("low", "carbs and glucose < 75"), SuggestionRules...)
	require.Equal(t, []Renamed{{records[0], "prevent-low", "low"}}, renames(t, SuggestionRules, s, records, before, changed, before))
}

// history is a series of days of readings each 5 minutes, with carbs and a dose each 4 hours
func history(days int) *Series {
	s := New(noon.AddDate(0, 0, -days), noon, noon, time.UTC)
	for at := s.From(); at.Before(noon); at = at.Add(5 * time.Minute) {
		s.Set(Glucose, at, float64(80+at.Minute()))
	}
	for at := s.From(); at.Before(noon); at = at.Add(4 * time.Hour) {
		s.Add(Insulin, at, 3)
		s.Add(Carbs, at.Add(10*time.Minute), 40)
	}
	return s
}

// An alarm's check: every alarm rule of glucose asked at the newest reading of 3 hours of readings
func BenchmarkAlarmCheck(b *testing.B) {
	vars := Vars{"urgent_low": 54, "low": 70, "low_minutes": 15, "high": 180, "high_minutes": 30, "urgent_high": 250,
		"rise": 30, "rise_minutes": 15, "drop": 30, "drop_minutes": 15, "predict_minutes": 30, "no_data_minutes": 20}
	s := New(noon.Add(-3*time.Hour), noon, noon, time.UTC)
	for at := s.From(); !at.After(noon); at = at.Add(5 * time.Minute) {
		s.Set(Glucose, at, 100)
	}
	newest, _ := s.Newest(Glucose)
	for b.Loop() {
		for _, rule := range AlarmRules[:8] {
			isAt(b, s, rule.Query, newest, vars)
		}
	}
}

// A report's replay: a rule with a window, and a sequence, over every minute of 31 days
func BenchmarkReplay31Days(b *testing.B) {
	s := history(31)
	window, _ := Parse("glucose > 100 for 30m")
	sequence, _ := Parse("insulin then carbs within 30m")
	for b.Loop() {
		periods(b, s, window, nil)
		matchesOf(b, s, sequence, nil)
	}
}

// A variable a rule names must have a value: asking without one is an error that names it, whichever way the rule
// is asked, and no value is assumed
func TestAVariableWithNoValueIsAnError(t *testing.T) {
	s := series(noon)
	s.Set(Glucose, noon, 62)
	low, err := Parse("glucose < $low for $minutes and delta(glucose[$range]) <= -$drop")
	require.NoError(t, err)
	require.Equal(t, []string{"drop", "low", "minutes", "range"}, Variables(low))
	some, none := Vars{"low": 70, "minutes": 10}, "no value for $drop, $range"

	_, err = s.Ask(low, noon, some)
	require.EqualError(t, err, none)
	var missing *VarsError
	require.ErrorAs(t, err, &missing)
	require.Equal(t, []string{"drop", "range"}, missing.Missing)
	is, err := s.At(low, noon, some)
	require.EqualError(t, err, none)
	require.False(t, is)
	_, err = s.Now(low, nil)
	require.EqualError(t, err, "no value for $drop, $low, $minutes, $range")
	_, err = New(noon, noon.Add(-time.Hour), noon, time.UTC).Now(low, some)
	require.EqualError(t, err, none)
	_, err = s.Where(low, some)
	require.EqualError(t, err, none)
	_, err = s.Matches(low, some)
	require.EqualError(t, err, none)
	_, err = s.Periods(low, some)
	require.EqualError(t, err, none)
	_, _, err = Reach(low, some)
	require.EqualError(t, err, none)
	all := Vars{"low": 70, "minutes": 10, "drop": 15, "range": 15}
	_, err = s.Compare(low, some, low, all)
	require.EqualError(t, err, none)
	_, err = s.Compare(low, all, low, some)
	require.EqualError(t, err, none)

	// Rules: every rule's variables, whichever is the first that is true
	rules := MustRules("reading", "glucose", "low", "glucose < $low", "high", "glucose > $high")
	_, err = rules.First(s, noon, Vars{"low": 70})
	require.EqualError(t, err, "no value for $high")
	_, err = rules.Compare(s, []time.Time{noon}, Vars{"low": 70}, rules, Vars{"low": 70, "high": 180})
	require.EqualError(t, err, "no value for $high")
	_, err = rules.Compare(s, []time.Time{noon}, Vars{"low": 70, "high": 180}, rules, Vars{"high": 180})
	require.EqualError(t, err, "no value for $low")

	// A value of 0 is a value, and a variable no rule names needs none
	require.False(t, isAt(t, s, low, noon, Vars{"low": 0, "minutes": 0, "drop": 0, "range": 0, "other": 1}))
	require.Equal(t, "reading", first(t, rules, s, noon, Vars{"low": 70, "high": 180}))
}
