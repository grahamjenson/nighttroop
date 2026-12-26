// Package sugarql is SugarQL, a query language over a site's data: a rule is a query, as "no glucose_reading for 20m"
// or "insulin then carbs within 20m", asked of a series of the site's values at a time. A query is written as a
// string or as the structs the string parses to. It is where an alarm, or the reason to suggest for a record, says
// what it looks for, in one language, so the rules of the codebase read the same way. It does no I/O: its caller
// gives the series the functions that load each metric.
package sugarql

import (
	"cmp"
	"maps"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
)

// Hold is how long a value of a state is still the state's value, for a metric whose Def does not say: a glucose
// reading is what glucose is until the next one, which can be late or missed. Day is the hold of a state that
// stands until its next value, as a basal rate: the series looks no further back for one.
const (
	Hold = 15 * time.Minute
	Day  = 24 * time.Hour
)

// MaxRange is the longest time a series is of, so a rule's cost is bounded
const MaxRange = 31 * Day

// Hour is the metric every time has: the hour of the day it is in, 0 to 23, in the series' timezone
const Hour = "hour"

// Kind is what a metric is of: an Event, as carbs or a dose, that is at the time it happened and no other, or a
// State, as glucose or a battery, that has a value at every time, known or not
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

// Series is a site's values from a time to another: each metric's, each at the time it is of. A metric is a name, as
// glucose_reading, carbs or insulin, that its caller chooses. A metric can have labels, as a battery's device, so
// that one name is of several things, as a Prometheus metric is: battery{device="phone"}.
//
// A series keeps the values only, each metric's in the order of their times, to the millisecond. A rule is asked at
// a time, and what it asks for (the newest value at or before a time, the values between two) is found by a binary
// search, so a rule of 10 days costs what one of 15 minutes does.
type Series struct {
	*data
	// Schema is what each metric is. It is Catalog unless its caller sets another.
	Schema Schema
	// scope are the labels a metric must have to be asked of, which With sets
	scope map[string]string
}

type data struct {
	// from and to are the times the series is of, in milliseconds, both of it
	from, to int64
	location *time.Location
	// tracks are each metric's values, by its key: its name and its labels
	tracks map[string]*track
	// set are the keys that were Set, so are states
	set map[string]bool
	// metrics are the keys of each name, and labels each key's labels
	metrics map[string][]string
	labels  map[string]map[string]string
	// loaders are the functions that fill a metric, each until it has run, loaded the metrics that were filled so,
	// in their order, and err the first error one returned
	loaders map[string]func(*Series) error
	loaded  []string
	err     error
}

// New is an empty series from a time to another, of at most MaxRange, the newest kept. Hours are in location.
func New(from, to time.Time, location *time.Location) *Series {
	if to.Sub(from) > MaxRange {
		from = to.Add(-MaxRange)
	}
	return &Series{Schema: Catalog, data: &data{from: from.UnixMilli(), to: to.UnixMilli(), location: location, tracks: map[string]*track{},
		set: map[string]bool{}, metrics: map[string][]string{}, labels: map[string]map[string]string{}, loaders: map[string]func(*Series) error{}}}
}

// From and To are the times the series is of, both of it, for a loader to read
func (s *Series) From() time.Time { return s.time(s.from) }
func (s *Series) To() time.Time   { return s.time(s.to) }

// time is a time of the series, in its timezone
func (s *Series) time(ms int64) time.Time { return time.UnixMilli(ms).In(s.location) }

// Load says how to fill a metric: a function that reads the metric's values of the series' time, from a database
// say, and Sets or Adds them. It runs once, the first time a rule asks of the metric, and never if none does, so a
// check reads only the data its rules need. If it returns an error, so does asking a rule that read the metric, and
// every rule asked of the series after.
func (s *Series) Load(metric string, fill func(*Series) error) {
	s.loaders[metric] = fill
}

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

// kind is whether a metric is a state or an event: as the schema says, or for a metric the schema does not have,
// as it was written to the series, an event when it was not written
func (s *Series) kind(metric string) Kind {
	if def, ok := s.Schema[metric]; ok {
		return def.Kind
	}
	s.fill(metric)
	for _, k := range s.metrics[metric] {
		if s.set[k] {
			return State
		}
	}
	return Event
}

// hold is how long a value of a state is still its value, in milliseconds: what its Def says, or Hold
func (s *Series) hold(metric string) int64 {
	if def := s.Schema[metric]; def.Hold > 0 {
		return def.Hold.Milliseconds()
	}
	return Hold.Milliseconds()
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

// pairsOf are labels given as pairs, each a name and then its value
func pairsOf(pairs []string) map[string]string {
	labels := map[string]string{}
	for i := 0; i+1 < len(pairs); i += 2 {
		labels[pairs[i]] = pairs[i+1]
	}
	return labels
}

// put gives a metric with the labels of pairs, each a name and then its value, a value at a time
func (s *Series) put(metric string, at time.Time, value float64, add bool, pairs []string) string {
	// A metric with no labels, as most are, or with one, has its key with no map made: a loader puts every row
	k := metric
	switch {
	case len(pairs) == 2:
		k = metric + "{" + pairs[0] + `="` + pairs[1] + `"}`
	case len(pairs) > 2:
		k = key(metric, pairsOf(pairs))
	}
	t := at.UnixMilli()
	if t < s.from || t > s.to {
		return k
	}
	if _, known := s.labels[k]; !known {
		s.labels[k], s.metrics[metric] = pairsOf(pairs), append(s.metrics[metric], k)
	}
	values := s.tracks[k]
	if values == nil {
		values = &track{}
		s.tracks[k] = values
	}
	values.entries, values.sorted, values.adds = append(values.entries, entry{at: t, value: value}), false, add
	return k
}

// Set says what a state is from a time, as glucose, insulin on board or a battery: it is the metric's value for its
// hold after, what its Def says or Hold, or until its next value. Labels are pairs of a name and its value, as
// "device", "phone". A time outside the series is ignored.
func (s *Series) Set(metric string, at time.Time, value float64, labels ...string) {
	s.set[s.put(metric, at, value, false, labels)] = true
}

// Add adds an event at the time it happened, as carbs eaten or insulin given: no other time has it. Events of one
// metric at the same millisecond are one event of their sum. A time outside the series is ignored.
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
	return &Series{data: s.data, Schema: s.Schema, scope: scope}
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
	return s.selected(metric, labels, nil, nil)
}

// selected are the keys of a rule's selector: the labels it names, and those whose values are its variables'. It
// makes nothing when every key of the metric is asked of, as a rule is asked at each value of a long series.
func (s *Series) selected(metric string, named, variables map[string]string, vars Vars) []string {
	if metric == Hour {
		return hourKeys
	}
	// A state that is of an event is asked of the event's values
	if of := s.Schema[metric].Of; of != "" {
		metric = of
	}
	s.fill(metric)
	all := s.metrics[metric]
	if len(named) == 0 && len(variables) == 0 && len(s.scope) == 0 {
		return all
	}
	asked := func(k string) bool {
		has := s.labels[k]
		for name, value := range named {
			if has[name] != value {
				return false
			}
		}
		for name, variable := range variables {
			if value, _ := vars[variable].(string); has[name] != value {
				return false
			}
		}
		for name, value := range s.scope {
			if own, labelled := has[name]; labelled && own != value {
				return false
			}
		}
		return true
	}
	for n, k := range all {
		if asked(k) {
			continue
		}
		// The first that is not asked of: the rest are gone through for those that are
		keys := slices.Clone(all[:n])
		for _, k := range all[n+1:] {
			if asked(k) {
				keys = append(keys, k)
			}
		}
		return keys
	}
	return all
}

// hourKeys is the one key of the hour of the day
var hourKeys = []string{Hour}

// track is the values of one metric: an entry for each time that has one, in the times' order. Finding the value at
// or before a time, or those between two, is a binary search, however long the series is.
type track struct {
	entries []entry
	// sorted is whether the entries are in order with one to a time, which they are made on the first read after a
	// write, so a loader can write in any order
	sorted bool
	// adds is whether values of one time are added, as events are, or the last written is kept, as a state's is
	adds bool
}

// entry is a value and the time it is of, in milliseconds
type entry struct {
	at    int64
	value float64
}

// read is the track's entries in order, one to a time
func (t *track) read() []entry {
	if t == nil {
		return nil
	}
	if !t.sorted {
		slices.SortStableFunc(t.entries, func(a, b entry) int { return cmp.Compare(a.at, b.at) })
		merged := t.entries[:0]
		for _, e := range t.entries {
			if n := len(merged); n > 0 && merged[n-1].at == e.at {
				if t.adds {
					e.value += merged[n-1].value
				}
				merged[n-1] = e
			} else {
				merged = append(merged, e)
			}
		}
		t.entries, t.sorted = merged, true
	}
	return t.entries
}

// from is the place in the entries of the first at or after a time
func from(entries []entry, at int64) int {
	return sort.Search(len(entries), func(n int) bool { return entries[n].at >= at })
}

// between are a key's entries from a time to another, both of them
func (s *Series) between(key string, first, last int64) []entry {
	entries := s.tracks[key].read()
	return entries[from(entries, first):from(entries, last+1)]
}

// quarter is the times an hour can start at: every timezone is a whole number of quarter hours from UTC
const quarter = int64(15 * time.Minute / time.Millisecond)

// value is what a metric is at a time: its newest value at the time or in the hold before it. With no hold it is
// the value of the time itself, as an event's is.
func (s *Series) value(key string, at, hold int64) (float64, bool) {
	if key == Hour {
		return float64(s.time(at).Hour()), true
	}
	entries := s.tracks[key].read()
	if n := from(entries, at+1) - 1; n >= 0 && entries[n].at >= at-hold {
		return entries[n].value, true
	}
	return 0, false
}

// Last is a metric's value at a time, as a rule reads it: its newest value at or before the time while that is still
// its value, within its hold (see Def). A metric with labels is the newest of any of them in the series' scope. A
// state that is of an event, as glucose is of glucose_reading, is its event's value. It runs the metric's loader.
func (s *Series) Last(metric string, at time.Time) (Value, bool) {
	t, hold := at.UnixMilli(), s.hold(metric)
	newest, found := Value{}, false
	for _, k := range s.keys(metric, nil) {
		entries := s.tracks[k].read()
		if n := from(entries, t+1) - 1; n >= 0 && entries[n].at >= t-hold && (!found || entries[n].at > newest.At.UnixMilli()) {
			newest, found = Value{Metric: k, At: s.time(entries[n].at), Value: entries[n].value}, true
		}
	}
	return newest, found
}

// aggregate is a function of a metric's values from a time to another, and whether it has a value. The functions
// are last, sum, count, min, max, avg, delta (the newest less the oldest), predict_linear and extrapolate (see Agg).
func (s *Series) aggregate(function, key string, first, last int64, ahead time.Duration) (float64, bool) {
	entries := s.between(key, first, last)
	n := float64(len(entries))
	// These read the ends of the values and how many there are, not each value: a rule with one of them and no
	// range, as count(glucose_reading) > 0, is asked at every reading of a long series
	switch {
	case function == "count":
		return n, true
	case n == 0:
		return 0, function == "sum"
	case function == "last":
		return entries[len(entries)-1].value, true
	case function == "delta":
		return entries[len(entries)-1].value - entries[0].value, n > 1
	case function == "extrapolate":
		// The newest value, going on for the time ahead as it went from the oldest
		oldest, newest := entries[0], entries[len(entries)-1]
		return newest.value + (newest.value-oldest.value)/float64(newest.at-oldest.at)*float64(ahead.Milliseconds()), n > 1
	}
	total, low, high := 0.0, math.Inf(1), math.Inf(-1)
	for _, e := range entries {
		total, low, high = total+e.value, min(low, e.value), max(high, e.value)
	}
	switch {
	case function == "sum":
		return total, true
	case function == "min":
		return low, true
	case function == "max":
		return high, true
	case function == "avg":
		return total / n, true
	case function == "predict_linear" && n > 1:
		// The line of least squares through the values, as Prometheus draws it, from the newest value
		newest, meanAt, mean, over, under := entries[len(entries)-1].at, 0.0, total/n, 0.0, 0.0
		for _, e := range entries {
			meanAt += float64(e.at-newest) / n
		}
		for _, e := range entries {
			x := float64(e.at-newest) - meanAt
			over, under = over+x*(e.value-mean), under+x*x
		}
		slope := over / under
		return mean - slope*meanAt + slope*float64(ahead.Milliseconds()), true
	}
	return 0, false
}

// marks are, for each metric a rule reads, how long after a value of the metric the rule's answer can change. A
// rule's answer changes at no other time, so asking it at those times is asking it at every time.
type marks map[string][]int64

// add adds other marks, each moved by a time
func (m marks) add(other marks, by int64) {
	for metric, after := range other {
		for _, ms := range after {
			if !slices.Contains(m[metric], ms+by) {
				m[metric] = append(m[metric], ms+by)
			}
		}
	}
}

// points are the times from a time to another, both of them, that a rule with the marks is asked at to know its
// answer at every time between: the two, and the millisecond before, of and after each time its answer can change
func (s *Series) points(m marks, first, last int64) []int64 {
	if first > last {
		return nil
	}
	points := []int64{first, last}
	add := func(at int64) {
		for _, point := range [3]int64{at - 1, at, at + 1} {
			if point > first && point < last {
				points = append(points, point)
			}
		}
	}
	for metric, after := range m {
		for _, ms := range after {
			if metric == Hour {
				for at := (first - ms) / quarter * quarter; at <= last-ms+1; at += quarter {
					add(at + ms)
				}
				continue
			}
			for _, k := range s.keys(metric, nil) {
				for _, e := range s.between(k, first-ms-1, last-ms+1) {
					add(e.at + ms)
				}
			}
		}
	}
	slices.Sort(points)
	return slices.Compact(points)
}
