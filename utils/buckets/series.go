// Package buckets is a site's data as a series of 5 minute buckets, timed by its glucose readings, and rules asked of
// it. A rule is a query over the buckets, written as a string, as "no glucose for 20m", or as the structs the string
// parses to. It is where an alarm, or the reason to suggest for a record, says what it looks for, in one format, so
// the rules of the codebase read the same way. It does no I/O: its caller fills the series.
package buckets

import (
	"math"
	"time"
)

// Step is how long a bucket is: the time between two readings of a glucose sensor
const Step = 5 * time.Minute

// Hold is how long a value that was Set is still the signal's value: a glucose reading is what glucose is until the
// next one, which can be late or missed
const Hold = 15 * time.Minute

// MaxBuckets is the most buckets a series has, 31 days, so a rule's cost is bounded
const MaxBuckets = 31 * 24 * 12

// Hour is the signal every bucket has: the hour of the day its middle is in, 0 to 23, in the series' timezone
const Hour = "hour"

// Series is the buckets from a time to another, the oldest first. Each has the values of its signals: a signal is a
// name, as glucose, carbs or insulin, that its caller chooses.
type Series struct {
	origin   time.Time
	location *time.Location
	buckets  []map[string]float64
	held     map[string]bool
}

// New is an empty series of the buckets that have from to to in them, with at most MaxBuckets, the newest kept. The
// buckets are timed by anchor, the time of a glucose reading: it is in the middle of its bucket, so readings that
// come a little early or late are still one to a bucket. Hours are in location.
func New(from, to, anchor time.Time, location *time.Location) *Series {
	phase := anchor.Add(-Step/2).Sub(from) % Step
	if phase > 0 {
		phase -= Step
	}
	origin := from.Add(phase)
	count := int(to.Sub(origin)/Step) + 1
	if count > MaxBuckets {
		origin, count = origin.Add(time.Duration(count-MaxBuckets)*Step), MaxBuckets
	}
	s := &Series{origin: origin, location: location, held: map[string]bool{}}
	if count > 0 {
		s.buckets = make([]map[string]float64, count)
	}
	return s
}

// Len is how many buckets the series has, and Time when the bucket at i starts
func (s *Series) Len() int             { return len(s.buckets) }
func (s *Series) Time(i int) time.Time { return s.origin.Add(time.Duration(i) * Step) }

// Index is the bucket a time is in, or -1 when the series does not have it
func (s *Series) Index(at time.Time) int {
	if at.Before(s.origin) {
		return -1
	}
	if i := int(at.Sub(s.origin) / Step); i < len(s.buckets) {
		return i
	}
	return -1
}

func (s *Series) put(signal string, at time.Time, value float64, add bool) {
	i := s.Index(at)
	if i < 0 {
		return
	}
	if s.buckets[i] == nil {
		s.buckets[i] = map[string]float64{}
	}
	if add {
		value += s.buckets[i][signal]
	}
	s.buckets[i][signal] = value
}

// Set says what a signal is at a time, as glucose, insulin on board or a battery: the newest in a bucket is the
// bucket's, and it is still the signal's value for Hold after. A time outside the series is ignored.
func (s *Series) Set(signal string, at time.Time, value float64) {
	s.held[signal] = true
	s.put(signal, at, value, false)
}

// Add adds an event to its bucket, as carbs eaten or insulin given: a bucket's value is the sum of its events, and
// the buckets after it do not have it. A time outside the series is ignored.
func (s *Series) Add(signal string, at time.Time, value float64) { s.put(signal, at, value, true) }

// own is the value a bucket itself has of a signal
func (s *Series) own(signal string, i int) (float64, bool) {
	if signal == Hour {
		return float64(s.Time(i).Add(Step / 2).In(s.location).Hour()), true
	}
	value, ok := s.buckets[i][signal]
	return value, ok
}

// value is what a signal is at a bucket: its own, or for a signal that was Set, the newest of the Hold before it
func (s *Series) value(signal string, i int) (float64, bool) {
	last := i
	if s.held[signal] {
		last = max(0, i-int(Hold/Step))
	}
	for ; i >= last; i-- {
		if value, ok := s.own(signal, i); ok {
			return value, true
		}
	}
	return 0, false
}

// trendSpan is how far back a trend is taken from, and minTrend the least its values must span to be trusted, so
// two values close together cannot make a steep one
const (
	trendSpan = 15 * time.Minute
	minTrend  = 5 * time.Minute
)

// aggregate is a function of a signal's own values in the buckets from first to last, and whether it has a value:
// last, sum, count, min, max, avg, delta (the newest less the oldest) or ahead (see Agg)
func (s *Series) aggregate(function, signal string, first, last int, ahead time.Duration) (float64, bool) {
	var values []float64
	var at []int
	for i := max(first, 0); i <= last; i++ {
		if value, ok := s.own(signal, i); ok {
			values, at = append(values, value), append(at, i)
		}
	}
	n := len(values)
	switch {
	case function == "count":
		return float64(n), true
	case function == "sum":
		total := 0.0
		for _, value := range values {
			total += value
		}
		return total, true
	case n == 0:
		return 0, false
	case function == "last":
		return values[n-1], true
	case function == "min", function == "max", function == "avg":
		low, high, total := math.Inf(1), math.Inf(-1), 0.0
		for _, value := range values {
			low, high, total = min(low, value), max(high, value), total+value
		}
		return map[string]float64{"min": low, "max": high, "avg": total / float64(n)}[function], true
	case function == "delta":
		return values[n-1] - values[0], n > 1
	case function == "ahead":
		over := time.Duration(at[n-1]-at[0]) * Step
		if over < minTrend {
			return 0, false
		}
		return values[n-1] + (values[n-1]-values[0])*float64(ahead)/float64(over), true
	}
	return 0, false
}
