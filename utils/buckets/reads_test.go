package buckets

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A rule says which metrics and variables it reads, how far from its bucket, and the most buckets a check of it
// looks at, so a check loads only what it needs and a rule a person wrote is bounded
func TestWhatARuleReads(t *testing.T) {
	const day = 24 * time.Hour
	tests := []struct {
		rule        string
		metrics     []string
		variables   []string
		back, ahead time.Duration
		cost        int
	}{
		{"carbs", []string{Carbs}, nil, 0, 0, 1},
		{"hour < 6", nil, nil, 0, 0, 1},
		{"glucose < 70", []string{Glucose}, nil, Hold, 0, 1},
		{"not glucose < 70", []string{Glucose}, nil, Hold, 0, 1},
		{"missing glucose", []string{Glucose}, nil, Hold, 0, 1},
		{"glucose < 70 for 30m", []string{Glucose}, nil, Hold + 30*time.Minute, 0, 31},
		{"glucose < $low for $minutes", []string{Glucose}, []string{"low", "minutes"}, Hold + 20*time.Minute, 0, 21},
		{"no insulin within 30m", []string{Insulin}, nil, 30 * time.Minute, 30 * time.Minute, 61},
		{"carbs in next 30m", []string{Carbs}, nil, 0, 30 * time.Minute, 31},
		{"delta(glucose[15m]) < 0", []string{Glucose}, nil, 15 * time.Minute, 0, 16},
		{"delta(glucose[15m]) <= -$drop and predict_linear(glucose[30m], $ahead) < $low", []string{Glucose}, []string{"ahead", "drop", "low"}, 30 * time.Minute, 0, 16 + 31},
		{"count_over_time(glucose) > 0", []string{Glucose}, nil, Whole, 0, 1441},
		{"count_over_time(glucose) > 0 and absent_over_time(glucose[20m])", []string{Glucose}, nil, Whole, 0, 1441 + 21},
		{"(count_over_time(carbs) > 1) for 1h", []string{Carbs}, nil, Whole, 0, 61 * 1441},
		{"not (carbs or cob >= 10)", []string{Carbs, COB}, nil, Hold, 0, 2},
		{"carbs and (insulin in last 30m or missing glucose)", []string{Carbs, Glucose, Insulin}, nil, 30 * time.Minute, 0, 33},
		{"(glucose > 180 for 24h) for 24h", []string{Glucose}, nil, 2*day + Hold, 0, 1441 * 1441},
		{"carbs then insulin within 20m then glucose < 70 within 2h until cob > 5", []string{Carbs, COB, Glucose, Insulin}, nil, Hold, 140 * time.Minute, 1 + 21 + 141 + 141},
		{"insulin then carbs within $wait until cob > 5 in last 1h", []string{Carbs, COB, Insulin}, []string{"wait"}, Hold + time.Hour, 20 * time.Minute, 1 + 21 + 21*61},
		{`battery{device="phone"} < $percent`, []string{Battery}, []string{"percent"}, Hold, 0, 1},
	}
	vars := Vars{"low": 70, "minutes": 20, "drop": 15, "ahead": 30, "wait": 20, "percent": 20}
	for _, tt := range tests {
		t.Run(tt.rule, func(t *testing.T) {
			query := mustParse(t, tt.rule)
			require.Equal(t, tt.metrics, Metrics(query))
			require.Equal(t, tt.variables, Variables(query))
			back, ahead, err := Reach(query, vars)
			require.NoError(t, err)
			require.Equal(t, tt.back, back)
			require.Equal(t, tt.ahead, ahead)
			require.Equal(t, tt.cost, Cost(query, vars, day))
		})
	}
}

// A length of time that is a variable with no value costs as much as the longest a rule can look
func TestTheCostOfAVariableWithNoValue(t *testing.T) {
	tests := []struct {
		rule    string
		vars    Vars
		longest time.Duration
		want    int
	}{
		{"glucose < 70 for $minutes", Vars{"minutes": 10}, 24 * time.Hour, 11},
		{"glucose < 70 for $minutes", nil, 24 * time.Hour, 1441},
		{"glucose < 70 for $minutes", nil, time.Hour, 61},
		{"delta(glucose[$range]) < 0", nil, time.Hour, 61},
		{"carbs then insulin within $wait", nil, time.Hour, 62},
	}
	for _, tt := range tests {
		t.Run(tt.rule, func(t *testing.T) {
			require.Equal(t, tt.want, Cost(mustParse(t, tt.rule), tt.vars, tt.longest))
		})
	}
}

// A metric is loaded by its function the first time a rule asks of it, once, and not at all if none does: a rule
// that an event decides does not load the metrics after it
func TestAMetricIsLoadedOnlyWhenARuleReadsIt(t *testing.T) {
	type asked struct {
		rule   string
		minute int
	}
	tests := []struct {
		name   string
		asked  []asked
		loaded []string
	}{
		{"nothing is asked", nil, nil},
		{"the hour reads nothing", []asked{{"hour = 12", 0}}, nil},
		{"one metric", []asked{{"glucose < 70", 0}}, []string{Glucose}},
		{"asked twice, loaded once", []asked{{"glucose < 70", 0}, {"glucose < 70 for 10m", 0}}, []string{Glucose}},
		{"no carbs decide the rule, so the doses are not read", []asked{{"carbs and insulin in last 30m", -60}}, []string{Carbs}},
		{"with carbs, the doses are read", []asked{{"carbs and insulin in last 30m", 0}}, []string{Carbs, Insulin}},
		{"carbs decide an or", []asked{{"carbs or glucose < 70", 0}}, []string{Carbs}},
		{"without them, the or reads on", []asked{{"carbs or glucose < 70", -60}}, []string{Carbs, Glucose}},
		{"a sequence that does not start reads its first step only", []asked{{"insulin then carbs within 30m", 0}}, []string{Insulin}},
		{"a sequence that starts reads its next step", []asked{{"insulin then carbs within 30m", -10}}, []string{Insulin, Carbs}},
		{"in the order they are read", []asked{{"glucose < 70", 0}, {"carbs", 0}, {"missing insulin", 0}}, []string{Glucose, Carbs, Insulin}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, runs := series(noon), map[string]int{}
			for metric, points := range map[string][]point{Glucose: {{Glucose, 0, 62, nil}}, Carbs: {{Carbs, 0, 15, nil}}, Insulin: {{Insulin, -10, 2, nil}}} {
				s.Load(metric, func(loading *Series) error {
					require.Equal(t, s.From(), loading.From())
					require.Equal(t, s.To(), loading.To())
					runs[metric]++
					fill(loading, points...)
					return nil
				})
			}
			for _, ask := range tt.asked {
				_, err := s.Ask(mustParse(t, ask.rule), noon.Add(minutes(ask.minute)), nil)
				require.NoError(t, err)
			}
			require.Equal(t, tt.loaded, s.Loaded())
			for _, metric := range tt.loaded {
				require.Equal(t, 1, runs[metric], metric)
			}
		})
	}
}

// A loader that fails is the error of the rule that read its metric, and of every rule asked after it: an answer
// from data that could not be read is not an answer
func TestALoaderThatFails(t *testing.T) {
	tests := []struct {
		name   string
		rules  []string
		errors []string // of each rule, "" for none
	}{
		{"a rule that does not read it", []string{"carbs"}, []string{""}},
		{"a rule that reads it", []string{"cob >= 10"}, []string{"the database is closed"}},
		{"a rule asked after it", []string{"carbs", "cob >= 10", "carbs"}, []string{"", "the database is closed", "the database is closed"}},
		{"a rule that another metric decides", []string{"insulin and cob >= 10", "carbs"}, []string{"", ""}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := fixtures["carbs only"]()
			s.Load(COB, func(*Series) error { return errors.New("the database is closed") })
			for i, rule := range tt.rules {
				is, err := s.At(mustParse(t, rule), noon, nil)
				if tt.errors[i] == "" {
					require.NoError(t, err, rule)
					continue
				}
				require.EqualError(t, err, tt.errors[i], rule)
				require.False(t, is, rule)
			}
		})
	}
}

// The values of a label are those of every metric, so asking for them loads every one
func TestLabelValuesLoadEveryMetric(t *testing.T) {
	s := series(noon)
	s.Load(Battery, func(s *Series) error { fill(s, point{Battery, 0, 15, []string{"device", "phone"}}); return nil })
	s.Load(Status, func(s *Series) error { fill(s, point{Status, 0, 1, []string{"device", "pump"}}); return nil })
	require.Equal(t, []string{"phone", "pump"}, s.Values("device"))
	require.Equal(t, []string{Battery, Status}, s.Loaded())
}
