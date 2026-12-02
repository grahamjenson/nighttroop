// Package sugarql is SugarQL, a query language over a site's data: a rule is a query, as "no glucose for 20m" or
// "insulin then carbs within 20m", asked of a series of 1 minute buckets timed by the site's glucose readings. A
// query is written as a string or as the structs the string parses to. It is where an alarm, or the reason to
// suggest for a record, says what it looks for, in one language, so the rules of the codebase read the same way. It
// does no I/O: its caller gives the series the functions that load each metric.
package sugarql

import (
	"maps"
	"math"
	"slices"
	"strings"
	"time"
)

// Step is how long a bucket is. It is shorter than the time between two readings of a glucose sensor, so that a
// rule's times are to the minute and events a few minutes apart are in their order.
const Step = time.Minute

// Hold is how long a value that was Set is still the metric's value, for a metric whose Def does not say: a glucose
// reading is what glucose is until the next one, which can be late or missed. Day is the hold of a state that
// stands until its next value, as a basal rate: the series looks no further back for one.
const (
	Hold = 15 * time.Minute
	Day  = 24 * time.Hour
)

// MaxBuckets is the most buckets a series has, 31 days, so a rule's cost is bounded
const MaxBuckets = 31 * 24 * 60

// Kind is what a metric is of: an Event, as carbs or a dose, that a bucket has or has not, or a State, as glucose or
// a battery, that has a value at every time, known or not
type Kind int

const (
	Event Kind = iota
	State
)

// Schema is the metrics rules can ask of, and what each is (Def): its kind, which says whether a metric with no
// value is not there (an event: no carbs were eaten) or not known (a state: there is no reading), and the type of
// its values, which is the type of a variable compared with it. It is what a rule a person wrote is checked
// against (Validate).
type Schema map[string]Def

// Hour is the metric every bucket has: the hour of the day its middle is in, 0 to 23, in the series' timezone
const Hour = "hour"

// Series is the buckets from a time to another, the oldest first. Each has the values of its metrics: a metric is a
// name, as glucose, carbs or insulin, that its caller chooses. A metric can have labels, as a battery's device, so
// that one name is of several things, as a Prometheus metric is: battery{device="phone"}.
type Series struct {
	*data
	// scope are the labels a metric must have to be asked of, which With sets
	scope map[string]string
}

// kind is whether a metric is a state or an event: as the schema says, or for a metric the schema does not have,
// as it was written to the series, an event when it was not written
func (s *Series) kind(metric string) Kind {
	if def, ok := s.Schema[metric]; ok {
		return def.Kind
	}
	s.fill(metric)
	for _, k := range s.metrics[metric] {
		if _, set := s.held[k]; set {
			return State
		}
	}
	return Event
}

// hold is how many buckets a value of a state is still its value for: what its Def says, or Hold
func (s *Series) hold(metric string) int {
	if def := s.Schema[metric]; def.Hold > 0 {
		return int(def.Hold / Step)
	}
	return int(Hold / Step)
}

type data struct {
	// Schema is the kind of each metric the series has no value of. It is Catalog unless its caller sets another.
	Schema   Schema
	origin   time.Time
	location *time.Location
	// buckets are each bucket's values, by a metric's key: its name and its labels
	buckets []map[string]float64
	// held are the keys that were Set, so are states
	held map[string]int
	// metrics are the keys of each name, and labels each key's labels
	metrics map[string][]string
	labels  map[string]map[string]string
	// loaders are the functions that fill a metric, each until it has run, loaded the metrics that were filled so,
	// in their order, and err the first error one returned
	loaders map[string]func(*Series) error
	loaded  []string
	err     error
}

// Load says how to fill a metric: a function that reads the metric's values of the series' time, from a database
// say, and Sets or Adds them. It runs once, the first time a rule asks of the metric, and never if none does, so a
// check reads only the data its rules need. If it returns an error, so does asking a rule that read the metric, and every rule asked of the series after.
func (s *Series) Load(metric string, fill func(*Series) error) {
	s.loaders[metric] = fill
}

// From and To are the time the series is of: when its oldest bucket starts and its newest ends, for a loader to read
func (s *Series) From() time.Time { return s.origin }
func (s *Series) To() time.Time   { return s.Time(s.Len()) }

// Loaded are the metrics whose loaders have run, in their order
func (s *Series) Loaded() []string { return slices.Clone(s.loaded) }

// fill runs a metric's loader if it has one that has not run
func (s *Series) fill(metric string) {
	fill, ok := s.loaders[metric]
	if !ok {
		return
	}
	delete(s.loaders, metric)
	s.loaded = append(s.loaded, metric)
	if err := fill(s); err != nil && s.err == nil {
		s.err = err
	}
}

// New is an empty series of the buckets that have from to to in them, with at most MaxBuckets, the newest kept. The
// buckets are timed by anchor, the time of a glucose reading: it is in the middle of its bucket, so a reading is
// never at the edge of one. Hours are in location.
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
	s := &Series{data: &data{Schema: Catalog, loaders: map[string]func(*Series) error{}, origin: origin, location: location, held: map[string]int{}, metrics: map[string][]string{},
		labels: map[string]map[string]string{}}}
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

// key is a metric's name with its labels, as Prometheus writes them: battery{device="phone"}
func key(metric string, labels map[string]string) string {
	if len(labels) == 0 {
		return metric
	}
	var parts []string
	for _, name := range slices.Sorted(maps.Keys(labels)) {
		parts = append(parts, name+`="`+labels[name]+`"`)
	}
	return metric + "{" + strings.Join(parts, ", ") + "}"
}

// put gives a bucket a value of a metric with the labels of pairs, each a name and then its value
func (s *Series) put(metric string, at time.Time, value float64, add bool, pairs []string) string {
	labels := map[string]string{}
	for i := 0; i+1 < len(pairs); i += 2 {
		labels[pairs[i]] = pairs[i+1]
	}
	k := key(metric, labels)
	i := s.Index(at)
	if i < 0 {
		return k
	}
	if _, known := s.labels[k]; !known {
		s.labels[k], s.metrics[metric] = labels, append(s.metrics[metric], k)
	}
	if s.buckets[i] == nil {
		s.buckets[i] = map[string]float64{}
	}
	if add {
		value += s.buckets[i][k]
	}
	s.buckets[i][k] = value
	return k
}

// Set says what a metric is at a time, as glucose, insulin on board or a battery: the newest in a bucket is the
// bucket's, and it is still the metric's value for its hold after: what its Def says, or Hold. Labels are pairs of a name and its value, as
// "device", "phone". A time outside the series is ignored.
func (s *Series) Set(metric string, at time.Time, value float64, labels ...string) {
	s.held[s.put(metric, at, value, false, labels)] = s.hold(metric)
}

// Add adds an event to its bucket, as carbs eaten or insulin given: a bucket's value is the sum of its events, and
// the buckets after it do not have it. A time outside the series is ignored.
func (s *Series) Add(metric string, at time.Time, value float64, labels ...string) {
	s.put(metric, at, value, true, labels)
}

// With is the series with only the metrics that have a label's value, and those with no such label: a rule that
// asks of several metrics of one device is asked of the device's.
func (s *Series) With(label, value string) *Series {
	scope := maps.Clone(s.scope)
	if scope == nil {
		scope = map[string]string{}
	}
	scope[label] = value
	return &Series{data: s.data, scope: scope}
}

// Values are the values the metrics of the series have of a label, in order, as each device. It runs every loader.
func (s *Series) Values(label string) []string {
	// Every metric is loaded, as any can have the label
	for _, metric := range slices.Sorted(maps.Keys(s.loaders)) {
		s.fill(metric)
	}
	var values []string
	for _, labels := range s.labels {
		if value, ok := labels[label]; ok && !slices.Contains(values, value) {
			values = append(values, value)
		}
	}
	slices.Sort(values)
	return values
}

// keys are the metrics of a name that a rule asks of: those with the labels the rule names, and with the series'
// scope where they have its labels. A rule that names no labels asks of each, and is true if it is of any, as a
// Prometheus alert is.
func (s *Series) keys(metric string, labels map[string]string) []string {
	if metric == Hour {
		return []string{Hour}
	}
	// A state that is of an event is asked of the event's values
	if of := s.Schema[metric].Of; of != "" {
		metric = of
	}
	s.fill(metric)
	var keys []string
	for _, k := range s.metrics[metric] {
		has, ok := s.labels[k], true
		for name, value := range labels {
			ok = ok && has[name] == value
		}
		for name, value := range s.scope {
			if own, labelled := has[name]; labelled && own != value {
				ok = false
			}
		}
		if ok {
			keys = append(keys, k)
		}
	}
	return keys
}

// own is the value a bucket itself has of a metric
func (s *Series) own(metric string, i int) (float64, bool) {
	if metric == Hour {
		return float64(s.Time(i).Add(Step / 2).In(s.location).Hour()), true
	}
	value, ok := s.buckets[i][metric]
	return value, ok
}

// value is what a state is at a bucket: the newest of its own values in the bucket and the hold buckets before it
func (s *Series) value(key string, i, hold int) (float64, bool) {
	for last := max(0, i-hold); i >= last; i-- {
		if value, ok := s.own(key, i); ok {
			return value, true
		}
	}
	return 0, false
}

// aggregate is a function of a metric's own values in the buckets from first to last, and whether it has a value.
// The functions have Prometheus's names: last_over_time, sum_over_time, count_over_time, min_over_time,
// max_over_time, avg_over_time, delta (the newest less the oldest) and predict_linear (see Agg).
func (s *Series) aggregate(function, metric string, first, last int, ahead time.Duration) (float64, bool) {
	var values, at []float64
	for i := max(first, 0); i <= last; i++ {
		if value, ok := s.own(metric, i); ok {
			values, at = append(values, value), append(at, float64(i))
		}
	}
	n, total, low, high := float64(len(values)), 0.0, math.Inf(1), math.Inf(-1)
	for _, value := range values {
		total, low, high = total+value, min(low, value), max(high, value)
	}
	switch {
	case function == "count_over_time":
		return n, true
	case function == "sum_over_time":
		return total, true
	case n == 0:
		return 0, false
	case function == "last_over_time":
		return values[len(values)-1], true
	case function == "min_over_time":
		return low, true
	case function == "max_over_time":
		return high, true
	case function == "avg_over_time":
		return total / n, true
	case function == "delta":
		return values[len(values)-1] - values[0], n > 1
	case function == "predict_linear" && n > 1:
		// The line of least squares through the values, as Prometheus draws it, from the bucket asked at
		meanAt, mean, over, under := 0.0, total/n, 0.0, 0.0
		for _, x := range at {
			meanAt += x / n
		}
		for j, x := range at {
			over, under = over+(x-meanAt)*(values[j]-mean), under+(x-meanAt)*(x-meanAt)
		}
		slope := over / under
		return mean + slope*(float64(last)-meanAt) + slope*float64(ahead)/float64(Step), true
	}
	return 0, false
}
