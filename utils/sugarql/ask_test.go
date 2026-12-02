package sugarql

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// What each part of a rule answers at a time: true, false, or unknown by the metrics that have no value. A state
// with no value is unknown, an event with none is not there, and rules join in Kleene's logic.
func TestWhatARuleAnswers(t *testing.T) {
	g, c := []string{Glucose}, []string{COB}
	tests := []struct {
		fixture string
		minute  int // from noon
		device  string
		rule    string
		want    Truth
		missing []string
	}{
		// Events and their values: the events of a time are added
		{"rising", 0, "", "carbs", True, nil},
		{"rising", 0, "", "carbs = 20", True, nil},
		{"rising", 0, "", "carbs > 20", False, nil},
		{"rising", 0, "", "insulin", False, nil},
		{"rising", 0, "", "insulin > 2", False, nil}, // an event with no value is not there
		{"rising", -10, "", "insulin >= 3", True, nil},
		{"rising", 0, "", "hour = 12", True, nil},
		{"rising", -1, "", "hour = 11", True, nil},
		// A state: a reading is glucose for the 12 minutes after it, and then glucose is not known
		{"rising", 0, "", "glucose_reading", True, nil},
		{"rising", 1, "", "glucose_reading", False, nil}, // no reading came in this minute
		{"rising", 0, "", "glucose_reading = 155", True, nil},
		{"rising", 1, "", "glucose_reading = 155", False, nil}, // an event has its value in its own minute only
		{"rising", 0, "", "glucose", True, nil},
		{"rising", 1, "", "glucose", True, nil}, // glucose has a value: the reading still stands
		{"rising", 16, "", "glucose", False, nil},
		{"rising", 0, "", "glucose = 155", True, nil},
		{"rising", 0, "", "glucose > $high", True, nil},
		{"rising", 12, "", "glucose = 155", True, nil},
		{"rising", 13, "", "glucose = 155", Unknown, g},
		// possibly is true where its rule is true or unknown: where it cannot be said to be false
		{"rising", 13, "", "possibly(glucose = 155)", True, nil},
		{"rising", 13, "", "possibly(glucose = 155 for 5m)", True, nil},
		{"rising", 12, "", "possibly(glucose = 150)", False, nil},
		// A range that ended a time before, with no start: the newest value of all those before
		{"rising", 13, "", "last_over_time(glucose offset 5m) = 155", True, nil},
		{"rising", 4, "", "last_over_time(glucose offset 5m) = 150", True, nil},
		{"rising", 0, "", "possibly(glucose = 155 for 5m)", False, nil}, // it was 150, 5 minutes before
		{"rising", 0, "", "possibly(cob > 0)", True, nil},
		{"rising", 0, "", "not possibly(cob > 0)", False, nil},
		{"empty", 0, "", "possibly(glucose < 70)", True, nil},
		{"empty", 0, "", "possibly(glucose < 70) at last glucose_reading", False, nil}, // with no reading to ask at
		// Asked at the newest reading, a rule is measured by readings: it is what it was at noon however long after
		{"rising", 16, "", "glucose = 155 at last glucose_reading", True, nil},
		{"rising", 55, "", "delta(glucose[15m]) = 15 at last glucose_reading", True, nil},
		{"rising", -5, "", "glucose = 150 at last glucose_reading", True, nil},
		{"rising", 30, "", "(insulin in last 15m) at last glucose_reading", True, nil},
		{"rising", 30, "", "insulin in last 15m", False, nil},
		{"rising", 0, "", "glucose > 0 at last cob", False, nil}, // no value of the metric to ask at
		{"empty", 0, "", "glucose > 0 at last glucose_reading", False, nil},
		{"rising", 0, "", "cob > 0", Unknown, c},
		{"rising", 0, "", "not cob > 0", Unknown, c},
		// Whether a state has a value is never unknown: no reading for the 15 minutes one is held
		{"rising", 0, "", "no cob for 15m", True, nil},
		{"rising", 0, "", "no glucose_reading for 15m", False, nil},
		// "for" is for the time or more: the newest reading is 15 minutes old at 15 minutes
		{"rising", 14, "", "no glucose_reading for 15m", False, nil},
		{"rising", 15, "", "no glucose_reading for 15m", True, nil},
		{"rising", 16, "", "no glucose_reading for 15m", True, nil},
		{"rising", 12, "", "no glucose", False, nil},
		{"rising", 13, "", "no glucose", True, nil},
		{"rising", 0, "", "no insulin for 9m", True, nil},
		{"rising", 0, "", "not (no cob for 15m)", False, nil},
		{"rising", 16, "", "no glucose_reading for 15m or glucose >= 70", True, nil},
		{"rising", 16, "", "glucose >= 70", Unknown, g},
		// Windows
		{"rising", 0, "", "insulin in last 10m", True, nil},
		{"rising", 0, "", "insulin in last 9m", False, nil},
		{"rising", 0, "", "insulin in next 40m", True, nil},
		{"rising", 0, "", "insulin in next 39m", False, nil},
		{"rising", 0, "", "insulin within 10m", True, nil},
		{"rising", 0, "", "no insulin within 9m", True, nil},
		{"rising", 0, "", "no insulin within 10m", False, nil},
		{"rising", 0, "", "insulin >= 3 in last 15m", True, nil},
		{"rising", 0, "", "glucose > 100 for 50m", True, nil},
		{"rising", 0, "", "glucose > 100 for 51m", False, nil}, // the reading of 100 is glucose until the next
		{"rising", 0, "", "glucose > 0 for 5h", Unknown, g},    // the first hours have no readings
		{"rising", 0, "", "glucose > 0 for 30h", Unknown, g},   // the series does not go back that far
		{"rising", 0, "", "hour >= 0 for 30h", Unknown, nil},
		{"rising", 0, "", "carbs > 0 for 30h", False, nil}, // a time with no carbs decides it
		{"rising", 20, "", "no glucose_reading for 19m", True, nil},
		{"rising", 19, "", "no glucose_reading for 20m", False, nil},
		{"rising", 20, "", "no glucose_reading for 20m", True, nil},
		{"rising", 20, "", "absent_over_time(glucose_reading[19m])", True, nil},
		{"rising", 0, "", "absent_over_time(insulin[9m])", True, nil},
		{"rising", -1, "", "absent_over_time(insulin[10m])", False, nil},
		{"rising", 0, "", "absent_over_time(insulin[10m])", True, nil},
		// Functions over a range
		{"rising", 0, "", "delta(glucose[15m]) = 15", True, nil},
		{"rising", 0, "", "delta(glucose[$wait]) >= 20", True, nil},
		{"rising", 0, "", "delta(glucose[4m]) = 0", Unknown, g}, // one reading has no change
		{"rising", 0, "", "predict_linear(glucose[15m], 30m) = 185", True, nil},
		{"rising", 0, "", "predict_linear(insulin[1h], 30m) > 0", False, nil}, // one value has no line
		// The line from the oldest value of the range to the newest: 140 to 155 in 15 minutes, for 30 more
		{"rising", 0, "", "extrapolate(glucose[15m], 30m) = 185", True, nil},
		{"rising", 0, "", "extrapolate(insulin[1h], 30m) > 0", False, nil},
		// A range that ended a time before: the dose 10 minutes before noon is in the 5 minutes to 5 minutes before
		{"rising", 0, "", "count_over_time(insulin[5m] offset 5m) = 1", True, nil},
		{"rising", 0, "", "count_over_time(insulin[4m] offset 5m) = 0", True, nil},
		{"rising", 10, "", "sum_over_time(carbs[10m] offset 5m) = 20", True, nil},
		{"rising", 16, "", "sum_over_time(carbs[10m] offset 5m) = 0", True, nil},
		{"rising", 0, "", "min_over_time(glucose[30m]) = 125", True, nil},
		{"rising", 0, "", "max_over_time(glucose) = 155", True, nil},
		{"rising", 0, "", "avg_over_time(glucose[5m]) = 152.5", True, nil},
		{"rising", 0, "", "last_over_time(insulin) = 3", True, nil},
		{"rising", 0, "", "sum_over_time(insulin[1h]) = 3", True, nil},
		{"rising", 0, "", "sum_over_time(insulin) = 3", True, nil},
		{"rising", 0, "", "count_over_time(glucose[1h]) = 12", True, nil},
		{"rising", 0, "", "min_over_time(cob) < 5", Unknown, c},
		{"rising", 0, "", "sum_over_time(cob) = 0", True, nil}, // a sum and a count of no values are 0
		{"rising", 0, "", "count_over_time(cob) > 0", False, nil},
		{"rising", 0, "", "max_over_time(carbs[2h]) > 50", False, nil},
		// A time the series does not have is unknown by everything the rule reads
		{"rising", -600, "", "glucose < 70 and carbs", Unknown, []string{Carbs, Glucose}},

		// Kleene's logic, with no glucose and no loop's report
		{"carbs only", 0, "", "glucose < 70", Unknown, g},
		{"carbs only", 0, "", "not glucose < 70", Unknown, g},
		{"carbs only", 0, "", "glucose < 70 or carbs", True, nil},
		{"carbs only", 0, "", "glucose < 70 or insulin", Unknown, g},
		{"carbs only", 0, "", "glucose < 70 and insulin", False, nil},
		{"carbs only", 0, "", "glucose < 70 and carbs", Unknown, g},
		{"carbs only", 0, "", "glucose < 70 and cob > 1", Unknown, []string{COB, Glucose}},
		{"carbs only", 0, "", "carbs and (cob > 1 or insulin)", Unknown, c},
		{"carbs only", 0, "", "carbs and (no glucose_reading for 15m or glucose >= 70)", True, nil},
		{"carbs only", 0, "", "not (glucose < 70 and insulin)", True, nil},
		{"carbs only", 0, "", "glucose > 180 for 30m", Unknown, g},
		{"carbs only", 0, "", "glucose > 180 in last 30m", Unknown, g},
		{"carbs only", 0, "", "no glucose > 180 for 30m", Unknown, g},
		{"carbs only", 0, "", "carbs for 30m", False, nil},
		{"carbs only", 0, "", "carbs in last 30m", True, nil},
		{"carbs only", 0, "", "no carbs for 30m", False, nil},
		{"carbs only", 0, "", "max_over_time(glucose[2h]) > 50", Unknown, g},
		{"carbs only", 0, "", "max_over_time(insulin[2h]) > 5", False, nil},
		{"carbs only", 0, "", "count_over_time(glucose) > 0", False, nil},
		// A sequence is unknown when a step that is unknown could have been its next
		{"carbs only", 0, "", "carbs then glucose < 70 within 30m", Unknown, g},
		{"carbs only", 0, "", "carbs then insulin within 30m", False, nil},
		{"carbs only", 0, "", "insulin then glucose < 70 within 30m", False, nil},
		{"carbs only", 0, "", "carbs then carbs within 5m until glucose < 70", True, nil},
		{"empty", 0, "", "glucose < 70 or carbs", Unknown, g},
		{"empty", 0, "", "no carbs within 1h", True, nil},

		// Each state stands for its own time: a basal rate until the next, a loop's report 15 minutes, a battery an
		// hour. An event, as a temp basal being set, is in its own minute.
		{"pump", -60, "", "basal = 0.8", True, nil},
		{"pump", -31, "", "basal = 0.8", True, nil},
		{"pump", -30, "", "basal = 1.5", True, nil},
		{"pump", -1, "", "basal > 1", True, nil},
		{"pump", 0, "", "basal = 0.8", True, nil},
		{"pump", -121, "", "basal > 0", Unknown, []string{Basal}},
		{"pump", -30, "", "temp_basal", True, nil},
		{"pump", -30, "", "temp_basal >= 1.5", True, nil},
		{"pump", -29, "", "temp_basal", False, nil},
		{"pump", -10, "", "temp_basal in last 30m and basal > 1", True, nil},
		{"pump", 0, "", "temp_basal in last 30m and basal > 1", False, nil},
		{"pump", 0, "", "iob >= 2", True, nil},
		{"pump", 5, "", "iob >= 2", True, nil},
		{"pump", 6, "", "iob >= 2", Unknown, []string{IOB}},
		{"pump", 0, "", "battery < 20", True, nil},
		{"pump", 20, "", "battery < 20", True, nil},
		{"pump", 21, "", "battery < 20", Unknown, []string{Battery}},
		{"pump", 21, "", "no battery", True, nil},

		// Labels: a rule that names one asks of the metrics that have it; one that names none is true if it is of any
		{"devices", 0, "", `battery{device="phone"} < 20`, True, nil},
		{"devices", 0, "", `battery{device="pump"} < 20`, False, nil},
		{"devices", 0, "", `battery{device="watch"} < 20`, Unknown, []string{Battery}},
		{"devices", 0, "", "battery < 20", True, nil},
		{"devices", 0, "", "battery > 50", True, nil},
		{"devices", 0, "", `min_over_time(battery{device="pump"}[1h]) = 80`, True, nil},
		{"devices", 0, "", "min_over_time(battery[1h]) = 15", True, nil},
		{"devices", 0, "", `no battery{device="watch"} for 15m`, True, nil},
		{"devices", 0, "", `no battery{device="phone"} for 15m`, False, nil},
		// Of any device, this joins the phone's battery with the pump's charging. Of one device, it does not.
		{"devices", 0, "", "battery < 20 and charging = 0", True, nil},
		{"devices", 0, "phone", "battery < 20 and charging = 0", False, nil},
		{"devices", 0, "pump", "battery < 20 and charging = 0", False, nil},
		{"devices", 0, "phone", "battery < 20 and charging = 1 and glucose = 100", True, nil}, // glucose has no device
		{"devices", 0, "watch", "battery < 20", Unknown, []string{Battery}},
	}
	vars := Vars{"high": 150, "wait": 20}
	for _, tt := range tests {
		t.Run(tt.fixture+"/"+tt.rule, func(t *testing.T) {
			s := fixtures[tt.fixture]()
			if tt.device != "" {
				s = s.With("device", tt.device)
			}
			answer, err := s.Ask(mustParse(t, tt.rule), noon.Add(minutes(tt.minute)), vars)
			require.NoError(t, err)
			require.Equal(t, Answer{Truth: tt.want, Missing: tt.missing}, answer)
			is, err := s.At(mustParse(t, tt.rule), noon.Add(minutes(tt.minute)), vars)
			require.NoError(t, err)
			require.Equal(t, tt.want == True, is)
		})
	}
	require.Equal(t, []string{"false", "true", "unknown"}, []string{False.String(), True.String(), Unknown.String()})
}

// A metric the series has no value of is a state or an event as its schema says, and an event when it does not say
func TestTheSchemaSaysWhatNoValueMeans(t *testing.T) {
	tests := []struct {
		name   string
		schema Schema
		rule   string
		want   Truth
	}{
		{"the catalog has cob as a state", Catalog, "cob > 1", Unknown},
		{"the catalog has insulin as an event", Catalog, "insulin > 1", False},
		{"no schema is an event", Schema{}, "cob > 1", False},
		{"a schema of its own", Schema{"steps": {Kind: State}}, "steps > 1", Unknown},
		{"a metric no schema has", Schema{"steps": {Kind: State}}, "jumps > 1", False},
		// The schema says what a metric is, however it was written
		{"carbs as a state", Schema{Carbs: {Kind: State}}, "carbs > 100", Unknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := fixtures["carbs only"]()
			s.Schema = tt.schema
			answer, err := s.Ask(mustParse(t, tt.rule), noon.Add(-time.Hour), nil)
			require.NoError(t, err)
			require.Equal(t, tt.want, answer.Truth)
		})
	}
}

// A sequence is its steps in their order, each within its time of the one before, with no time between the
// first and the last that its until is true at; and a match says when each step was
func TestTheStepsOfASequence(t *testing.T) {
	type steps = []int // minutes from noon, the first the match's own
	tests := []struct {
		rule string
		want []steps
	}{
		// The intervention that led to another: each dose against a high with the low's carbs after it
		{`insulin{reason="high"} then carbs{reason="low"} within 6h`, []steps{{0, 100}}},
		{`insulin{reason="high"} then carbs{reason="low"} within 1h`, nil},
		// Three steps
		{"insulin then glucose < 70 within 2h then carbs within 15m", []steps{{0, 90, 100}}},
		// A step can be at the time of the step before it
		{"carbs then carbs within 5m", []steps{{100, 100}, {110, 110}}},
		// The earliest time of a step that leads on is taken: the second carbs, as glucose is not 65 within 310
		// minutes of the first
		{"insulin then carbs within 2h then glucose = 65 within 310m", []steps{{0, 110, 420}}},
		// Until: glucose under 70 is between the first dose and its carbs
		{"insulin then carbs within 6h until glucose < 70", nil},
		// The first dose has a low before its carbs, so "until carbs" does not stop it; it has carbs before 65
		{"insulin then glucose < 70 within 8h until carbs", []steps{{0, 90}, {180, 420}}},
		{"insulin then glucose = 65 within 8h until carbs", []steps{{180, 420}}},
		// A reading is glucose for 12 minutes, so the low is a first step for all that time, and is one match, at the
		// time it started, with the first carbs after it
		{"glucose < 70 then carbs within 1h until insulin", []steps{{90, 100}}},
		// A rule that is not a sequence has one step, its time
		{"carbs >= 15", []steps{{100}}},
		{"cob > 5", nil},
	}
	for _, tt := range tests {
		t.Run(tt.rule, func(t *testing.T) {
			s := fixtures["day"]()
			var want []Match
			var times []time.Time
			for _, steps := range tt.want {
				match := Match{At: at(s, steps[0])}
				for _, minute := range steps {
					match.Steps = append(match.Steps, at(s, minute))
				}
				want, times = append(want, match), append(times, match.At)
			}
			matches, err := s.Matches(mustParse(t, tt.rule), nil)
			require.NoError(t, err)
			require.Equal(t, want, matches)
			where, err := s.Where(mustParse(t, tt.rule), nil)
			require.NoError(t, err)
			require.Equal(t, times, where)
		})
	}
	require.False(t, isAt(t, fixtures["day"](), Seq{}, noon, nil))
}

// The first rule that is true is the time's: one that is false or unknown is passed over
func TestTheFirstRule(t *testing.T) {
	rules := MustRules("low", "carbs and glucose < 70", "loop", "carbs and cob < 5", "carbs", "carbs", "dose", "insulin")
	tests := []struct {
		fixture string
		minute  int
		want    string
	}{
		{"carbs only", 0, "carbs"}, // low and loop are unknown
		{"carbs only", -5, ""},
		{"rising", 0, "carbs"}, // low is false, loop unknown
		{"rising", -10, "dose"},
		{"day", 100, "low"},
		{"empty", 0, ""},
	}
	for _, tt := range tests {
		t.Run(tt.fixture, func(t *testing.T) {
			require.Equal(t, tt.want, first(t, rules, fixtures[tt.fixture](), noon.Add(minutes(tt.minute)), nil))
		})
	}
}
