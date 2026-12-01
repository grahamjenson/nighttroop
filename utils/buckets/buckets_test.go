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

// A series is timed by a reading: the reading is in the middle of its bucket, so one a little early or late is in
// the bucket of its turn
func TestSeriesIsTimedByAReading(t *testing.T) {
	s := series(noon)
	i := s.Index(noon)
	require.Equal(t, noon.Add(-150*time.Second), s.Time(i))
	require.Equal(t, i, s.Index(noon.Add(2*time.Minute)))
	require.Equal(t, i, s.Index(noon.Add(-2*time.Minute)))
	require.Equal(t, i+1, s.Index(noon.Add(4*time.Minute)))
	require.Equal(t, i-1, s.Index(noon.Add(-6*time.Minute)))
	require.Equal(t, -1, s.Index(noon.Add(-7*time.Hour)))
	require.Equal(t, -1, s.Index(noon.Add(2*time.Hour)))
	// A time outside it is ignored, and a series is never more than MaxBuckets
	s.Set(Glucose, noon.Add(-7*time.Hour), 100)
	require.False(t, s.Now(Agg{Func: "count", Signal: Glucose, Op: ">", Value: Number{}}, nil))
	require.Equal(t, MaxBuckets, New(noon.AddDate(-1, 0, 0), noon, noon, time.UTC).Len())
	require.Equal(t, 0, New(noon, noon.Add(-time.Hour), noon, time.UTC).Len())
}

// A rule's string and its structs are the same rule: the string parses to the structs, and the structs' string
// parses back to them
func TestARuleIsAStringOrStructs(t *testing.T) {
	glucose, insulin, carbs := Is{Signal: Glucose}, Is{Signal: Insulin}, Is{Signal: Carbs}
	tests := map[string]Query{
		"carbs":                      carbs,
		"glucose < 70":               Is{Signal: Glucose, Op: "<", Value: Number{Value: 70}},
		"glucose >= $low":            Is{Signal: Glucose, Op: ">=", Value: Number{Var: "low"}},
		"no glucose for 20m":         Window{Of: glucose, Quant: None, Dir: Back, Span: Span{Length: minutes(20)}},
		"glucose > 180 for 2h":       Window{Of: Is{Signal: Glucose, Op: ">", Value: Number{Value: 180}}, Quant: All, Dir: Back, Span: Span{Length: 2 * time.Hour}},
		"insulin in last 30m":        Window{Of: insulin, Quant: Any, Dir: Back, Span: Span{Length: minutes(30)}},
		"carbs in next $window":      Window{Of: carbs, Quant: Any, Dir: Next, Span: Span{Var: "window"}},
		"no insulin within 30m":      Window{Of: insulin, Quant: None, Dir: Around, Span: Span{Length: minutes(30)}},
		"no insulin":                 Not{Of: insulin},
		"not (carbs or insulin)":     Not{Of: Or{carbs, insulin}},
		"delta(glucose, 15m) <= -15": Agg{Func: "delta", Signal: Glucose, Span: Span{Length: minutes(15)}, Op: "<=", Value: Number{Value: 15, Negative: true}},
		"count(glucose) > 0":         Agg{Func: "count", Signal: Glucose, Op: ">", Value: Number{}},
		// "then" is a rule and the next within a time after it
		"insulin then carbs within 20m":  And{insulin, Window{Of: carbs, Quant: Any, Dir: Next, Span: Span{Length: minutes(20)}}},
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
	for _, rule := range append(append(Rules{}, AlarmRules...), SuggestionRules...) {
		again, err := Parse(rule.Query.String())
		require.NoError(t, err, rule.Query.String())
		require.Equal(t, rule.Query, again, rule.Query.String())
	}
}

// A string that is not a rule is refused, with what is wrong with it
func TestAStringThatIsNotARuleIsRefused(t *testing.T) {
	for text, want := range map[string]string{
		"":                           "is not a signal",
		"glucose <":                  "a number is expected",
		"glucose < seventy":          "a number is expected",
		"glucose for":                "a length of time is expected",
		"glucose for 20":             "a length of time is expected",
		"glucose in 20m":             `"last" or "next" is expected`,
		"insulin then carbs":         `"within" is expected`,
		"(glucose < 70":              `")" is expected`,
		"glucose < 70 70":            "is not expected",
		"and":                        "is not a signal",
		"sum(carbs, 30m)":            "an operator is expected",
		"glucose < 70; drop table x": "cannot read",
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
	s.Add(Carbs, noon.Add(time.Minute), 8)
	s.Add(Insulin, noon.Add(minutes(-10)), 3)
	s.Add(Insulin, noon.Add(minutes(40)), 1)
	vars := Vars{"high": 150, "wait": 20}
	for text, want := range map[string]bool{
		"carbs":                         true,
		"carbs = 20":                    true, // the events of a bucket are added
		"insulin":                       false,
		"insulin in last 10m":           true,
		"insulin in last 5m":            false,
		"insulin in next 40m":           true,
		"insulin in next 30m":           false,
		"insulin within 10m":            true,
		"no insulin within 5m":          true,
		"no insulin within 10m":         false,
		"insulin >= 3 in last 15m":      true,
		"glucose = 155":                 true,
		"glucose > $high":               true,
		"glucose > 100 for 50m":         true,
		"glucose > 100 for 55m":         false, // the reading 55 minutes before is 100
		"glucose > 0 for 5h":            false, // the first hours have no readings
		"glucose > 0 for 30h":           false, // the series does not go back that far
		"delta(glucose, 15m) = 15":      true,
		"delta(glucose, $wait) >= 20":   true,
		"ahead(glucose, 30m) = 185":     true,
		"min(glucose, 30m) = 125":       true,
		"max(glucose) = 155":            true,
		"avg(glucose, 5m) = 152.5":      true,
		"sum(insulin, 1h) = 3":          true,
		"sum(insulin) = 3":              true,
		"count(glucose, 1h) = 12":       true,
		"last(insulin) = 3":             true,
		"hour = 12":                     true,
		"cob > 0":                       false, // a signal with no value is not more or less than a number
		"not cob > 0":                   true,
		"min(cob) < 5":                  false,
		"sum(cob) = 0":                  true,
		"insulin then carbs within 10m": false, // asked at the carbs, not at the dose
	} {
		query, err := Parse(text)
		require.NoError(t, err, text)
		require.Equal(t, want, s.At(query, noon, vars), text)
	}
	then, _ := Parse("insulin then carbs within 10m")
	require.Equal(t, []time.Time{s.Time(s.Index(noon.Add(minutes(-10))))}, s.Where(then, nil))
	// A reading is glucose for 15 minutes after it, and no longer: then the bucket has no glucose
	held, _ := Parse("glucose = 155")
	require.True(t, s.At(held, noon.Add(minutes(15)), nil))
	require.False(t, s.At(held, noon.Add(minutes(20)), nil))
	silent, _ := Parse("no glucose for 20m")
	require.False(t, s.At(silent, noon.Add(minutes(20)), nil))
	require.True(t, s.At(silent, noon.Add(minutes(25)), nil))
	require.True(t, s.Now(silent, nil))
	newest, ok := s.Newest(Glucose)
	require.True(t, ok)
	require.Equal(t, s.Time(s.Index(noon)), newest)
	_, ok = s.Newest(COB)
	require.False(t, ok)
	require.False(t, s.At(held, noon.Add(-10*time.Hour), nil))
}
