package buckets

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Vars are the values a rule's variables have when it is asked, as the settings of the person it is asked for:
// "glucose < $low" with Vars{"low": 70}. A variable where a rule has a length of time is in minutes.
type Vars map[string]float64

// Query is a rule: a question asked of a bucket of a series, that is true of it or not. Its String is the rule as a
// string, which Parse reads back to the same Query.
type Query interface {
	// eval is whether the rule is true of the bucket at i
	eval(s *Series, i int, vars Vars) bool
	String() string
}

// Number is a number of a rule: itself, or the variable named, less than nothing when Negative
type Number struct {
	Value    float64
	Var      string
	Negative bool
}

func (n Number) of(vars Vars) float64 {
	value := n.Value
	if n.Var != "" {
		value = vars[n.Var]
	}
	if n.Negative {
		return -value
	}
	return value
}

func (n Number) String() string {
	text := strconv.FormatFloat(n.Value, 'f', -1, 64)
	if n.Var != "" {
		text = "$" + n.Var
	}
	if n.Negative {
		return "-" + text
	}
	return text
}

// Span is a length of time of a rule: itself, or the minutes of the variable named. It is counted in buckets, a part
// of one as a whole one.
type Span struct {
	Length time.Duration
	Var    string
}

func (s Span) buckets(vars Vars) int {
	length := s.Length
	if s.Var != "" {
		length = time.Duration(vars[s.Var] * float64(time.Minute))
	}
	return int((length + Step - 1) / Step)
}

func (s Span) String() string {
	if s.Var != "" {
		return "$" + s.Var
	}
	if s.Length%time.Hour == 0 && s.Length > 0 {
		return fmt.Sprintf("%dh", s.Length/time.Hour)
	}
	return fmt.Sprintf("%dm", s.Length/time.Minute)
}

// compare is whether a value is to another as an operator says: < <= > >= = or !=
func compare(value float64, op string, to float64) bool {
	switch op {
	case "<":
		return value < to
	case "<=":
		return value <= to
	case ">":
		return value > to
	case ">=":
		return value >= to
	case "=":
		return value == to
	}
	return op == "!=" && value != to
}

// Is asks about a signal at a bucket. With no Op it asks whether the bucket has its own value of it: "carbs" is
// whether carbs were eaten in the bucket. With an Op it compares the signal's value, which for a signal that was Set
// is the newest of the Hold before: "glucose < 70". It is false while the signal has no value. With Labels it asks
// of the signals that have them, as battery{device="phone"}; of several signals, it is true if it is of any.
type Is struct {
	Signal string
	Labels map[string]string
	Op     string
	Value  Number
}

func (q Is) eval(s *Series, i int, vars Vars) bool {
	for _, k := range s.keys(q.Signal, q.Labels) {
		if q.Op == "" {
			if _, ok := s.own(k, i); ok {
				return true
			}
		} else if value, ok := s.value(k, i); ok && compare(value, q.Op, q.Value.of(vars)) {
			return true
		}
	}
	return false
}

func (q Is) String() string {
	if q.Op == "" {
		return key(q.Signal, q.Labels)
	}
	return key(q.Signal, q.Labels) + " " + q.Op + " " + q.Value.String()
}

// Agg compares a function of a signal's own values over a range: the buckets of the Range up to the bucket, or all
// the buckets up to it with no Range. It is written as Prometheus writes it, and its functions have Prometheus's
// names:
//
//	delta(glucose[15m]) <= -15                the newest value less the oldest
//	max_over_time(glucose[30m]) < 70          also min_, avg_, sum_, count_ and last_over_time
//	count_over_time(glucose) > 0              with no range, all the buckets before
//	predict_linear(glucose[15m], 30m) < 70    what the signal will be the time Ahead, on the line through the range
//
// It is false while the function has no value: with no values, or for delta and predict_linear with one. Unlike
// Prometheus, a range is whole buckets, the bucket asked at and those before it, and delta is not stretched to the
// ends of the range.
type Agg struct {
	Func   string
	Signal string
	Labels map[string]string
	Range  Span
	Ahead  Span
	Op     string
	Value  Number
}

func (q Agg) eval(s *Series, i int, vars Vars) bool {
	first := 0
	if q.Range != (Span{}) {
		first = i - q.Range.buckets(vars)
	}
	for _, k := range s.keys(q.Signal, q.Labels) {
		value, ok := s.aggregate(q.Func, k, first, i, time.Duration(q.Ahead.buckets(vars))*Step)
		if ok && compare(value, q.Op, q.Value.of(vars)) {
			return true
		}
	}
	return false
}

func (q Agg) String() string {
	text := q.Func + "(" + key(q.Signal, q.Labels)
	if q.Range != (Span{}) {
		text += "[" + q.Range.String() + "]"
	}
	if q.Func == "predict_linear" {
		text += ", " + q.Ahead.String()
	}
	return text + ") " + q.Op + " " + q.Value.String()
}

// The buckets a Window is of, from the bucket it is asked at: the Span before it and itself (Back), the Span after it
// and itself (Next), or both (Around)
const (
	Back   = "back"
	Next   = "next"
	Around = "around"
)

// How many of a Window's buckets its rule is true of: at least one (Any), every one (All) or not one (None)
const (
	Any  = "any"
	All  = "all"
	None = "none"
)

// Window asks a rule of the buckets near a bucket, and how many it is true of:
//
//	insulin in last 30m      Any, Back      insulin in the bucket or the 30 minutes before
//	carbs in next 30m        Any, Next      carbs in the bucket or the 30 minutes after
//	insulin within 15m       Any, Around    insulin 15 minutes or less before or after
//	glucose > 180 for 30m    All, Back      every bucket of the last 30 minutes, which the series must have
//	no glucose for 20m       None, Back     no bucket of the last 20 minutes; also absent_over_time(glucose[20m])
//	no insulin within 30m    None, Around   no bucket 30 minutes or less before or after
//
// The buckets the series does not have are left out, but All needs every one.
type Window struct {
	Of    Query
	Quant string
	Dir   string
	Span  Span
}

func (q Window) eval(s *Series, i int, vars Vars) bool {
	n, first, last := q.Span.buckets(vars), i, i
	if q.Dir != Next {
		first = i - n
	}
	if q.Dir != Back {
		last = i + n
	}
	if q.Quant == All && (first < 0 || last >= s.Len()) {
		return false
	}
	for j := max(first, 0); j <= min(last, s.Len()-1); j++ {
		if q.Of.eval(s, j, vars) != (q.Quant == All) {
			return q.Quant == Any
		}
	}
	return q.Quant != Any
}

func (q Window) String() string {
	of, words := group(q.Of), map[string]string{Back: " in last ", Next: " in next ", Around: " within "}[q.Dir]
	switch {
	case q.Quant == None && q.Dir == Back:
		return "no " + of + " for " + q.Span.String()
	case q.Quant == None:
		return "no " + of + words + q.Span.String()
	case q.Quant == All:
		return of + " for " + q.Span.String()
	}
	return of + words + q.Span.String()
}

// Seq is a sequence of steps, as Elastic's EQL has: "insulin then carbs within 20m then glucose < 70 within 2h". It
// is true of a bucket its first step is true of, when each next step is true of a bucket that is the one before's or
// in the step's Within after it. A step can be in the bucket of the step before it: a dose and its carbs given
// together are a sequence. With Until, no bucket between the first step's and the last step's is one that Until is
// true of: "insulin then carbs within 2h until glucose < 70".
type Seq struct {
	First Query
	Then  []Then
	Until Query
}

// Then is a step of a sequence after its first: a rule, and how long after the step before it can be
type Then struct {
	Of     Query
	Within Span
}

func (q Seq) eval(s *Series, i int, vars Vars) bool { return q.match(s, i, vars) != nil }

// match is the bucket of each step of the sequence that starts at the bucket at i, the earliest of each, or nil
// when it does not start there
func (q Seq) match(s *Series, i int, vars Vars) []int {
	if q.First == nil || !q.First.eval(s, i, vars) {
		return nil
	}
	// The last step is no later than the first bucket after the first step's that Until is true of
	limit := s.Len() - 1
	for j := i + 1; q.Until != nil && j < limit; j++ {
		if q.Until.eval(s, j, vars) {
			limit = j
		}
	}
	// A step that was tried at a bucket and did not lead to the last step is not tried there again
	failed := map[[2]int]bool{}
	var from func(step int, path []int) []int
	from = func(step int, path []int) []int {
		if step == len(q.Then) {
			return path
		}
		before := path[len(path)-1]
		for j := before; j <= min(before+q.Then[step].Within.buckets(vars), limit); j++ {
			if failed[[2]int{step, j}] || !q.Then[step].Of.eval(s, j, vars) {
				continue
			}
			if found := from(step+1, append(path, j)); found != nil {
				return found
			}
			failed[[2]int{step, j}] = true
		}
		return nil
	}
	return from(0, []int{i})
}

func (q Seq) String() string {
	text := ""
	if q.First != nil {
		text = sub(q.First)
	}
	for _, step := range q.Then {
		text += " then " + group(step.Of) + " within " + step.Within.String()
	}
	if q.Until != nil {
		text += " until " + sub(q.Until)
	}
	return text
}

// sub is a rule as a part of a sequence that can have a window: in brackets if it has words of its own
func sub(q Query) string {
	switch q.(type) {
	case And, Or, Seq:
		return "(" + q.String() + ")"
	}
	return q.String()
}

// And is true of a bucket that every one of its rules is true of, and Or of one that any is. Not is true of a bucket
// its rule is not.
type (
	And []Query
	Or  []Query
	Not struct{ Of Query }
)

func (q And) eval(s *Series, i int, vars Vars) bool {
	for _, each := range q {
		if !each.eval(s, i, vars) {
			return false
		}
	}
	return true
}

func (q Or) eval(s *Series, i int, vars Vars) bool {
	for _, each := range q {
		if each.eval(s, i, vars) {
			return true
		}
	}
	return false
}

func (q Not) eval(s *Series, i int, vars Vars) bool { return !q.Of.eval(s, i, vars) }

func (q And) String() string { return join(q, " and ") }
func (q Or) String() string  { return join(q, " or ") }
func (q Not) String() string { return "not " + group(q.Of) }

// group is a rule as a part of another: in brackets, unless it asks of one signal
func group(q Query) string {
	switch q.(type) {
	case Is, Agg:
		return q.String()
	}
	return "(" + q.String() + ")"
}

func join(rules []Query, word string) string {
	parts := make([]string, len(rules))
	for i, rule := range rules {
		parts[i] = rule.String()
		// A rule of both words says in brackets which is asked first. A Not's or a Window's words would take what
		// follows them, so each is in brackets too.
		switch rule.(type) {
		case And, Or, Not, Window, Seq:
			parts[i] = "(" + parts[i] + ")"
		}
	}
	return strings.Join(parts, word)
}

// At is whether a rule is true of the bucket a time is in. It is false of a time the series does not have.
func (s *Series) At(q Query, at time.Time, vars Vars) bool {
	i := s.Index(at)
	return i >= 0 && q.eval(s, i, vars)
}

// Now is whether a rule is true of the newest bucket, as an alarm asks
func (s *Series) Now(q Query, vars Vars) bool {
	return s.Len() > 0 && q.eval(s, s.Len()-1, vars)
}

// Newest is the time of the newest bucket that has its own value of a signal, and whether one has. A rule of
// glucose alone is asked there, so that it is measured by readings: time that passes with no reading does not make
// "glucose < 70 for 15m" true.
func (s *Series) Newest(signal string) (time.Time, bool) {
	for i := s.Len() - 1; i >= 0; i-- {
		if (Is{Signal: signal}).eval(s, i, nil) {
			return s.Time(i), true
		}
	}
	return time.Time{}, false
}

// Where is when each bucket a rule is true of starts, the oldest first
func (s *Series) Where(q Query, vars Vars) []time.Time {
	var times []time.Time
	for i := range s.buckets {
		if q.eval(s, i, vars) {
			times = append(times, s.Time(i))
		}
	}
	return times
}

// Match is a bucket a rule is true of: when it starts and, for a sequence, when the bucket of each of its steps
// does, so that what led to what can be shown. For a rule that is not a sequence, its one step is the bucket.
type Match struct {
	At    time.Time
	Steps []time.Time
}

// Matches are the buckets a rule is true of, the oldest first, each with its steps
func (s *Series) Matches(q Query, vars Vars) []Match {
	var matches []Match
	for i := range s.buckets {
		steps := []int{i}
		if sequence, ok := q.(Seq); ok {
			steps = sequence.match(s, i, vars)
		} else if !q.eval(s, i, vars) {
			steps = nil
		}
		if steps == nil {
			continue
		}
		match := Match{At: s.Time(i)}
		for _, step := range steps {
			match.Steps = append(match.Steps, s.Time(step))
		}
		matches = append(matches, match)
	}
	return matches
}

// Rule is a rule with the name of what it finds, as an alarm's type or a reason
type Rule struct {
	Name  string
	Query Query
}

// Rules are rules in the order they are asked: the first that is true of a bucket is the bucket's
type Rules []Rule

// First is the name of the first rule that is true of the bucket a time is in, or "" with none
func (r Rules) First(s *Series, at time.Time, vars Vars) string {
	for _, rule := range r {
		if s.At(rule.Query, at, vars) {
			return rule.Name
		}
	}
	return ""
}

// MustRules are the rules of names and strings, in pairs, in their order. It panics on a string that is not a rule,
// so is for rules written in the code.
func MustRules(pairs ...string) Rules {
	rules := Rules{}
	for i := 0; i+1 < len(pairs); i += 2 {
		query, err := Parse(pairs[i+1])
		if err != nil {
			panic(fmt.Sprintf("buckets: rule %s: %v", pairs[i], err))
		}
		rules = append(rules, Rule{Name: pairs[i], Query: query})
	}
	return rules
}
