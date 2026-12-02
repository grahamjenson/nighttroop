package sugarql

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// reading is how long a reading is glucose
const reading = 12 * time.Minute

// A rule says which metrics and variables it reads, how far from its time, and the most minutes a check of it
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
		{"glucose < 70", []string{Glucose}, nil, reading, 0, 1},
		{"not glucose < 70", []string{Glucose}, nil, reading, 0, 1},
		{"no glucose_reading for 15m", []string{GlucoseReading}, nil, Hold, 0, 16},
		{"no glucose", []string{Glucose}, nil, reading, 0, 1},
		{"basal > 1", []string{Basal}, nil, Day, 0, 1},
		{"glucose < 70 for 30m", []string{Glucose}, nil, reading + 30*time.Minute, 0, 31},
		{"glucose < $low for $minutes", []string{Glucose}, []string{"low", "minutes"}, reading + 20*time.Minute, 0, 21},
		{"no insulin within 30m", []string{Insulin}, nil, 30 * time.Minute, 30 * time.Minute, 61},
		{"carbs in next 30m", []string{Carbs}, nil, 0, 30 * time.Minute, 31},
		{"delta(glucose[15m]) < 0", []string{Glucose}, nil, 15 * time.Minute, 0, 16},
		{"possibly(glucose < 70 for 30m)", []string{Glucose}, nil, reading + 30*time.Minute, 0, 31},
		{"glucose < 70 for 15m at last glucose_reading", []string{Glucose, GlucoseReading}, nil, Whole, 0, 16},
		{"count_over_time(carbs[10m] offset 5m) > 0", []string{Carbs}, nil, 15 * time.Minute, 0, 11},
		{"delta(glucose[15m]) <= -$drop and predict_linear(glucose[30m], $ahead) < $low", []string{Glucose}, []string{"ahead", "drop", "low"}, 30 * time.Minute, 0, 16 + 31},
		{"count_over_time(glucose) > 0", []string{Glucose}, nil, Whole, 0, 1441},
		{"count_over_time(glucose) > 0 and absent_over_time(glucose[20m])", []string{Glucose}, nil, Whole, 0, 1441 + 21},
		{"(count_over_time(carbs) > 1) for 1h", []string{Carbs}, nil, Whole, 0, 61 * 1441},
		{"not (carbs or cob >= 10)", []string{Carbs, COB}, nil, Hold, 0, 2},
		{"carbs and (insulin in last 30m or no glucose_reading for 15m)", []string{Carbs, GlucoseReading, Insulin}, nil, 30 * time.Minute, 0, 48},
		{"(glucose > 180 for 24h) for 24h", []string{Glucose}, nil, 2*day + reading, 0, 1441 * 1441},
		{"carbs then insulin within 20m then glucose < 70 within 2h until cob > 5", []string{Carbs, COB, Glucose, Insulin}, nil, Hold, 140 * time.Minute, 1 + 21 + 141 + 141},
		{"insulin then carbs within $wait until cob > 5 in last 1h", []string{Carbs, COB, Insulin}, []string{"wait"}, Hold + time.Hour, 20 * time.Minute, 1 + 21 + 21*61},
		{`battery{device="phone"} < $percent`, []string{Battery}, []string{"percent"}, time.Hour, 0, 1},
		{`battery{device=$device} < $percent and no device_status{device=$device} for 30m`, []string{Battery, DeviceStatus}, []string{"device", "percent"}, time.Hour, 0, 1 + 31},
	}
	vars := Vars{"low": 70, "minutes": 20, "drop": 15, "ahead": 30, "wait": 20, "percent": 20, "device": "phone"}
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
		{"a state is loaded as the event it is of", []asked{{"glucose < 70", 0}}, []string{GlucoseReading}},
		{"the event", []asked{{"no glucose_reading for 20m", 0}}, []string{GlucoseReading}},
		{"asked twice, loaded once", []asked{{"glucose < 70", 0}, {"glucose_reading", 0}, {"glucose < 70 for 10m", 0}}, []string{GlucoseReading}},
		{"no carbs decide the rule, so the doses are not read", []asked{{"carbs and insulin in last 30m", -60}}, []string{Carbs}},
		{"with carbs, the doses are read", []asked{{"carbs and insulin in last 30m", 0}}, []string{Carbs, Insulin}},
		{"carbs decide an or", []asked{{"carbs or glucose < 70", 0}}, []string{Carbs}},
		{"without them, the or reads on", []asked{{"carbs or glucose < 70", -60}}, []string{Carbs, GlucoseReading}},
		{"a sequence that does not start reads its first step only", []asked{{"insulin then carbs within 30m", 0}}, []string{Insulin}},
		{"a sequence that starts reads its next step", []asked{{"insulin then carbs within 30m", -10}}, []string{Insulin, Carbs}},
		{"in the order they are read", []asked{{"glucose < 70", 0}, {"carbs", 0}, {"no insulin for 15m", 0}}, []string{GlucoseReading, Carbs, Insulin}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, runs := series(noon), map[string]int{}
			for metric, points := range map[string][]point{GlucoseReading: {{Glucose, 0, 62, nil}}, Carbs: {{Carbs, 0, 15, nil}}, Insulin: {{Insulin, -10, 2, nil}}} {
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
	s.Load(DeviceStatus, func(s *Series) error { fill(s, point{DeviceStatus, 0, 1, []string{"device", "pump"}}); return nil })
	require.Equal(t, []string{"phone", "pump"}, s.Values("device"))
	require.Equal(t, []string{Battery, DeviceStatus}, s.Loaded())
}

// Every variable has a type: the type a rule states, or else the type of what it is compared with
func TestTheTypeOfAVariable(t *testing.T) {
	tests := []struct {
		rule string
		want map[string]string
	}{
		{"carbs", map[string]string{}},
		{"glucose < 70 for 30m", map[string]string{}},
		{"glucose < $low", map[string]string{"low": "glucose"}},
		{"glucose < $low for $minutes", map[string]string{"low": "glucose", "minutes": "minutes"}},
		{"carbs <= $few and insulin > $dose and cob >= $on_board", map[string]string{"few": "grams", "dose": "units", "on_board": "grams"}},
		{"battery < $percent and hour < $wake", map[string]string{"percent": "percent", "wake": "hour"}},
		{"delta(glucose[$range]) <= -$drop", map[string]string{"range": "minutes", "drop": "glucose_change"}},
		{"delta(battery[1h]) < $fall", map[string]string{"fall": "number"}},
		{"predict_linear(glucose[15m], $ahead) < $low", map[string]string{"ahead": "minutes", "low": "glucose"}},
		{"sum_over_time(carbs[1h] offset $ago) > 0", map[string]string{"ago": "minutes"}},
		{`battery{device=$device} < $percent`, map[string]string{"device": "text", "percent": "percent"}},
		{"max_over_time(glucose[1h]) > $high and sum_over_time(carbs[2h]) > $carbs", map[string]string{"high": "glucose", "carbs": "grams"}},
		{"count_over_time(glucose[1h]) < $few", map[string]string{"few": "count"}},
		{"insulin then carbs within $wait until glucose < $low", map[string]string{"wait": "minutes", "low": "glucose"}},
		{"no insulin within $alone", map[string]string{"alone": "minutes"}},
		// A metric the schema has no type of is a number, and a rule can state the type
		{"status = $state", map[string]string{"state": "number"}},
		{"steps > $many", map[string]string{"many": "number"}},
		{"steps > $many::count", map[string]string{"many": "count"}},
		{"glucose < $low::glucose", map[string]string{"low": "glucose"}},
	}
	for _, tt := range tests {
		t.Run(tt.rule, func(t *testing.T) {
			got := map[string]string{}
			for name, typ := range VariableTypes(mustParse(t, tt.rule), Catalog) {
				got[name] = typ.Name
			}
			require.Equal(t, tt.want, got)
		})
	}
}

// A type is the values a variable can have
func TestTheValuesOfAType(t *testing.T) {
	tests := []struct {
		typ   string
		value float64
		wrong string
	}{
		{"glucose", 70, ""},
		{"glucose", 20, ""},
		{"glucose", 1000, ""},
		{"glucose", 3.9, "3.9 is outside glucose: 20 to 1000 mg/dL"}, // mmol/L, not converted
		{"glucose", -70, "-70 is outside glucose: 20 to 1000 mg/dL"},
		{"glucose", 1001, "1001 is outside glucose: 20 to 1000 mg/dL"},
		{"glucose_change", 0, ""},
		{"glucose_change", 501, "501 is outside glucose_change: 0 to 500 mg/dL"},
		{"minutes", 0, ""},
		{"minutes", 15, ""},
		{"minutes", -1, "-1 is outside minutes: 0 to 44640 min"},
		{"minutes", 1.5, "1.5 is not a whole number, as minutes is"},
		{"units", 0.05, ""},
		{"units", 501, "501 is outside units: 0 to 500 U"},
		{"grams", 1001, "1001 is outside grams: 0 to 1000 g"},
		{"percent", 100, ""},
		{"percent", 101, "101 is outside percent: 0 to 100 %"},
		{"hour", 23, ""},
		{"hour", 24, "24 is outside hour: 0 to 23 h"},
		{"hour", 6.5, "6.5 is not a whole number, as hour is"},
		{"count", 3, ""},
		{"count", -1, "-1 is outside count: 0 to 44640"},
		{"number", -5.5, ""},
		{"number", 2e9, "2000000000 is outside number: -1000000000 to 1000000000"},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprint(tt.typ, " ", tt.value), func(t *testing.T) {
			require.Equal(t, tt.wrong, Types[tt.typ].wrong(tt.value))
		})
	}
}
