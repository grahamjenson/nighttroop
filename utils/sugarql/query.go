package sugarql

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Truth is a rule's answer of a bucket: True, False, or Unknown when a state it compares has no value, as glucose
// with no reading. Rules join in Kleene's logic, as Nocturne's alert engine does: "a and b" is False if either is,
// else Unknown if either is; "a or b" is True if either is, else Unknown if either is; "not" keeps Unknown. So a
// rule is never True or False by a value that is not there.
type Truth int8

const (
	False Truth = iota
	True
	Unknown
)

func (t Truth) String() string { return [...]string{"false", "true", "unknown"}[t] }

// Vars are the values a rule's variables have when it is asked, as the settings of the person it is asked for:
// "glucose < $low" with Vars{"low": 70}. A variable where a rule has a length of time is in minutes. Every variable
// a rule names must have a value: asking a rule without one is an error (*VarsError), never a value assumed. A
// default is its caller's to give.
type Vars map[string]float64

// VarsError is the error of asking a rule whose variables do not all have values of their types: Missing are those
// with no value, in order, and Invalid why each value that is not one of its variable's type is not
type VarsError struct {
	Missing []string
	Invalid []string
}

func (e *VarsError) Error() string {
	var parts []string
	if e.Missing != nil {
		parts = append(parts, "no value for "+list(e.Missing, "$"))
	}
	return strings.Join(append(parts, e.Invalid...), "; ")
}

// Variables are the variables a rule names, each once, in order
func Variables(q Query) []string {
	var names []string
	add := func(vars ...string) {
		for _, name := range vars {
			if name != "" {
				names = union(names, []string{name})
			}
		}
	}
	visit(q, func(q Query) {
		switch q := q.(type) {
		case Is:
			add(q.Value.Var)
		case Agg:
			add(q.Value.Var, q.Range.Var, q.Ahead.Var)
		case Window:
			add(q.Span.Var)
		case Seq:
			for _, step := range q.Then {
				add(step.Within.Var)
			}
		}
	})
	return names
}

// bound is the error of the variables rules name that vars has no value of, or a value that is not one of the
// variable's type by the schema, or nil when it has a value of its type for every one
func bound(schema Schema, vars Vars, rules ...Query) error {
	var missing, invalid []string
	for _, rule := range rules {
		for _, name := range Variables(rule) {
			if _, ok := vars[name]; !ok {
				missing = union(missing, []string{name})
			}
		}
		for name, typ := range VariableTypes(rule, schema) {
			if value, ok := vars[name]; ok {
				if why := typ.wrong(value); why != "" {
					invalid = union(invalid, []string{"$" + name + " of " + why})
				}
			}
		}
	}
	if missing != nil || invalid != nil {
		return &VarsError{Missing: missing, Invalid: invalid}
	}
	return nil
}

// Query is a rule: a question asked of a bucket of a series. Its String is the rule as a string, which Parse reads
// back to the same Query.
type Query interface {
	// eval is the rule's answer of the bucket at i and, when it is Unknown, the metrics it is unknown by
	eval(s *Series, i int, vars Vars) (Truth, []string)
	String() string
}

// Number is a number of a rule: itself, or the variable named, less than nothing when Negative. Type is the type a
// rule states after a variable, as "$low::glucose", for one whose type is not that of what it is compared with.
type Number struct {
	Value    float64
	Var      string
	Type     string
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
	if n.Type != "" {
		text += "::" + n.Type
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

func (s Span) of(vars Vars) time.Duration {
	if s.Var != "" {
		return time.Duration(vars[s.Var] * float64(time.Minute))
	}
	return s.Length
}

func (s Span) buckets(vars Vars) int { return int((s.of(vars) + Step - 1) / Step) }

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

// answer is a comparison's answer of the metrics of a name: True if it is true of any; else False if any had a
// value, or the metric is an event, which with no value is not there; else Unknown by the metric, a state that is
// not known
func (s *Series) answer(metric string, any, known bool) (Truth, []string) {
	switch {
	case any:
		return True, nil
	case known || s.kind(metric) == Event:
		return False, nil
	}
	return Unknown, []string{metric}
}

// Is asks about a metric at a bucket. An event is in the bucket it happened in and no other; a state has the newest
// value it was given, for its hold after.
//
// With no Op it asks whether the metric is there: "carbs" is whether carbs were eaten in the bucket, "glucose_reading"
// whether a reading came in it, and "glucose" whether glucose has a value, a reading still standing. That is never
// Unknown, so "no glucose" is how a rule says there is no value to compare. With an Op it compares the value:
// "glucose < 70", "carbs <= 20". With no value to compare, an event's answer is False and a state's is Unknown.
//
// With Labels it asks of the metrics that have them, as battery{device="phone"}; of several, it is true if it is of
// any.
type Is struct {
	Metric string
	Labels map[string]string
	Op     string
	Value  Number
}

func (q Is) eval(s *Series, i int, vars Vars) (Truth, []string) {
	any, known, hold := false, q.Op == "", 0
	if s.kind(q.Metric) == State {
		hold = s.hold(q.Metric)
	}
	for _, k := range s.keys(q.Metric, q.Labels) {
		if value, ok := s.value(k, i, hold); ok {
			any, known = any || q.Op == "" || compare(value, q.Op, q.Value.of(vars)), true
		}
	}
	return s.answer(q.Metric, any, known)
}

func (q Is) String() string {
	if q.Op == "" {
		return key(q.Metric, q.Labels)
	}
	return key(q.Metric, q.Labels) + " " + q.Op + " " + q.Value.String()
}

// Agg compares a function of the values a metric was given over a range, a state's as an event's: the buckets of the Range up to the bucket, or all
// the buckets up to it with no Range. It is written as Prometheus writes it, and its functions have Prometheus's
// names:
//
//	delta(glucose[15m]) <= -15                the newest value less the oldest
//	max_over_time(glucose[30m]) < 70          also min_, avg_, sum_, count_ and last_over_time
//	count_over_time(glucose) > 0              with no range, all the buckets before
//	predict_linear(glucose[15m], 30m) < 70    what the metric will be the time Ahead, on the line through the range
//
// A count and a sum of no values are 0. Another function with no values, or delta and predict_linear with one, has
// no value: an event's answer is then False and a state's Unknown. Unlike Prometheus, a range is whole buckets, the
// bucket asked at and those before it, and delta is not stretched to the ends of the range.
type Agg struct {
	Func   string
	Metric string
	Labels map[string]string
	Range  Span
	Ahead  Span
	Op     string
	Value  Number
}

func (q Agg) eval(s *Series, i int, vars Vars) (Truth, []string) {
	first := 0
	if q.Range != (Span{}) {
		first = i - q.Range.buckets(vars)
	}
	keys, any, known := s.keys(q.Metric, q.Labels), false, false
	if len(keys) == 0 && (q.Func == "count_over_time" || q.Func == "sum_over_time") {
		return s.answer(q.Metric, compare(0, q.Op, q.Value.of(vars)), true)
	}
	for _, k := range keys {
		if value, ok := s.aggregate(q.Func, k, first, i, q.Ahead.of(vars)); ok {
			any, known = any || compare(value, q.Op, q.Value.of(vars)), true
		}
	}
	return s.answer(q.Metric, any, known)
}

func (q Agg) String() string {
	text := q.Func + "(" + key(q.Metric, q.Labels)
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
//	glucose > 180 for 30m    All, Back      every bucket of the last 30 minutes
//	no glucose for 20m       None, Back     no bucket of the last 20 minutes; also absent_over_time(glucose[20m])
//	no insulin within 30m    None, Around   no bucket 30 minutes or less before or after
//
// A bucket whose answer is Unknown leaves the window Unknown, unless another bucket decides it: one that is True
// for Any, False for All, True for None. The buckets the series does not have are left out, but All is Unknown
// without every one: the series does not go back far enough to say.
type Window struct {
	Of    Query
	Quant string
	Dir   string
	Span  Span
}

func (q Window) eval(s *Series, i int, vars Vars) (Truth, []string) {
	n, first, last := q.Span.buckets(vars), i, i
	if q.Dir != Next {
		first = i - n
	}
	if q.Dir != Back {
		last = i + n
	}
	// Whether an event is in the window is found without asking of each bucket, however long the window is
	if is, ok := q.Of.(Is); ok && is.Op == "" && q.Quant != All && is.Metric != Hour && s.kind(is.Metric) == Event {
		for _, k := range s.keys(is.Metric, is.Labels) {
			if len(s.between(k, max(first, 0), last)) > 0 {
				return map[bool]Truth{true: True, false: False}[q.Quant == Any], nil
			}
		}
		return map[bool]Truth{true: False, false: True}[q.Quant == Any], nil
	}
	// What one bucket's answer decides the window by, and the window's answer when none does
	decides, decided, otherwise := True, True, False
	switch q.Quant {
	case All:
		decides, decided, otherwise = False, False, True
	case None:
		decided, otherwise = False, True
	}
	// Without every bucket, All cannot be known true
	unknown := q.Quant == All && (first < 0 || last >= s.Len())
	var missing []string
	if unknown {
		missing = Metrics(q.Of)
	}
	for j := max(first, 0); j <= min(last, s.Len()-1); j++ {
		truth, by := q.Of.eval(s, j, vars)
		if truth == decides {
			return decided, nil
		}
		if truth == Unknown {
			unknown, missing = true, union(missing, by)
		}
	}
	if unknown {
		return Unknown, missing
	}
	return otherwise, nil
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
// true of: "insulin then carbs within 2h until glucose < 70". It is Unknown when it has no such steps but a step
// that is Unknown could have been one.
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

func (q Seq) eval(s *Series, i int, vars Vars) (Truth, []string) {
	steps, missing := q.match(s, i, vars)
	switch {
	case steps != nil:
		return True, nil
	case missing != nil:
		return Unknown, missing
	}
	return False, nil
}

// match is the bucket of each step of the sequence that starts at the bucket at i, the earliest of each, or nil
// when it does not start there, with the metrics a step that could have been one is unknown by
func (q Seq) match(s *Series, i int, vars Vars) ([]int, []string) {
	if q.First == nil {
		return nil, nil
	}
	first, missing := q.First.eval(s, i, vars)
	if first != True {
		return nil, missing
	}
	// The last step is no later than the first bucket after the first step's that Until is true of
	limit := s.Len() - 1
	for j := i + 1; q.Until != nil && j < limit; j++ {
		truth, by := q.Until.eval(s, j, vars)
		if truth == True {
			limit = j
		}
		missing = union(missing, by)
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
			if failed[[2]int{step, j}] {
				continue
			}
			truth, by := q.Then[step].Of.eval(s, j, vars)
			if missing = union(missing, by); truth == True {
				if found := from(step+1, append(path, j)); found != nil {
					return found
				}
			}
			failed[[2]int{step, j}] = true
		}
		return nil
	}
	if steps := from(0, []int{i}); steps != nil {
		return steps, nil
	}
	return nil, missing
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

// And is True of a bucket that every one of its rules is True of, and Or of one that any is, in Kleene's logic (see
// Truth). Not is True of a bucket its rule is False of, and Unknown of one it is Unknown of.
type (
	And []Query
	Or  []Query
	Not struct{ Of Query }
)

// kleene joins rules' answers: decides is the answer of one rule that is the answer of them all (False for and,
// True for or), and otherwise the answer when every rule's is the other
func kleene(rules []Query, s *Series, i int, vars Vars, decides, otherwise Truth) (Truth, []string) {
	var missing []string
	unknown := false
	for _, each := range rules {
		truth, by := each.eval(s, i, vars)
		if truth == decides {
			return decides, nil
		}
		if truth == Unknown {
			unknown, missing = true, union(missing, by)
		}
	}
	if unknown {
		return Unknown, missing
	}
	return otherwise, nil
}

func (q And) eval(s *Series, i int, vars Vars) (Truth, []string) {
	return kleene(q, s, i, vars, False, True)
}

func (q Or) eval(s *Series, i int, vars Vars) (Truth, []string) {
	return kleene(q, s, i, vars, True, False)
}

func (q Not) eval(s *Series, i int, vars Vars) (Truth, []string) {
	truth, missing := q.Of.eval(s, i, vars)
	switch truth {
	case True:
		return False, nil
	case False:
		return True, nil
	}
	return Unknown, missing
}

func (q And) String() string { return join(q, " and ") }
func (q Or) String() string  { return join(q, " or ") }
func (q Not) String() string { return "not " + group(q.Of) }

// union is the metrics of two lists, each once, in order
func union(a, b []string) []string {
	for _, metric := range b {
		if !slices.Contains(a, metric) {
			a = append(a, metric)
		}
	}
	slices.Sort(a)
	return a
}

// group is a rule as a part of another: in brackets, unless it asks of one metric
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

// visit calls a function with a rule and every rule in it
func visit(q Query, each func(Query)) {
	if q == nil {
		return
	}
	each(q)
	switch q := q.(type) {
	case And:
		for _, part := range q {
			visit(part, each)
		}
	case Or:
		for _, part := range q {
			visit(part, each)
		}
	case Not:
		visit(q.Of, each)
	case Window:
		visit(q.Of, each)
	case Seq:
		visit(q.First, each)
		for _, step := range q.Then {
			visit(step.Of, each)
		}
		visit(q.Until, each)
	}
}

// Metrics are the metrics a rule reads, each once, in order: what its check must load, and what a change of must
// ask it again. A rule of no metric but the hour reads none.
func Metrics(q Query) []string {
	var metrics []string
	visit(q, func(q Query) {
		name := ""
		switch q := q.(type) {
		case Is:
			name = q.Metric
		case Agg:
			name = q.Metric
		}
		if name != "" && name != Hour {
			metrics = union(metrics, []string{name})
		}
	})
	return metrics
}

// Whole is the Reach of a rule that reads every bucket before the one it is asked at, as count_over_time(glucose)
const Whole = time.Duration(math.MaxInt64)

// Reach is how far a rule reads from the bucket it is asked at: back before it and ahead after it. A check that
// asks a rule now needs a series of only its reach back, so it loads only that much. It is Whole back for a rule
// with a function of no range. It is an error if a variable the rule names has no value of its type, by the
// Catalog.
func Reach(q Query, vars Vars) (back, ahead time.Duration, err error) {
	if err := bound(Catalog, vars, q); err != nil {
		return 0, 0, err
	}
	back, ahead = reach(q, vars)
	return back, ahead, nil
}

func reach(q Query, vars Vars) (back, ahead time.Duration) {
	add := func(a, b time.Duration) time.Duration {
		if a == Whole || b == Whole {
			return Whole
		}
		return a + b
	}
	switch q := q.(type) {
	case Is:
		if def := Catalog[q.Metric]; def.Kind == State && def.Hold > 0 {
			return def.Hold, 0
		} else if def.Kind == State {
			return Hold, 0
		}
	case Agg:
		if q.Range == (Span{}) {
			return Whole, 0
		}
		return q.Range.of(vars), 0
	case Not:
		return reach(q.Of, vars)
	case And, Or:
		parts, _ := q.(And)
		if or, ok := q.(Or); ok {
			parts = And(or)
		}
		for _, part := range parts {
			b, a := reach(part, vars)
			back, ahead = max(back, b), max(ahead, a)
		}
	case Window:
		back, ahead = reach(q.Of, vars)
		if q.Dir != Next {
			back = add(back, q.Span.of(vars))
		}
		if q.Dir != Back {
			ahead = add(ahead, q.Span.of(vars))
		}
	case Seq:
		back, ahead = reach(q.First, vars)
		after := time.Duration(0)
		for _, step := range q.Then {
			after = add(after, step.Within.of(vars))
			b, a := reach(step.Of, vars)
			back, ahead = max(back, b), max(ahead, add(after, a))
		}
		if q.Until != nil {
			b, a := reach(q.Until, vars)
			back, ahead = max(back, b), max(ahead, add(after, a))
		}
	}
	return back, ahead
}

// Answer is a rule's answer of a bucket, and when it is Unknown, the metrics it is unknown by: those with no value
// that the answer needs
type Answer struct {
	Truth   Truth
	Missing []string
}

// Ask is a rule's answer of the bucket a time is in. It is Unknown of a time the series does not have. It is an
// error if a variable the rule names has no value, or if a metric it read could not be loaded; so are the other
// ways to ask a rule.
func (s *Series) Ask(q Query, at time.Time, vars Vars) (Answer, error) {
	if err := bound(s.Schema, vars, q); err != nil {
		return Answer{Truth: Unknown}, err
	}
	i := s.Index(at)
	if i < 0 {
		return Answer{Truth: Unknown, Missing: Metrics(q)}, nil
	}
	truth, missing := q.eval(s, i, vars)
	return Answer{Truth: truth, Missing: missing}, s.err
}

// At is whether a rule is True of the bucket a time is in: not when it is False or Unknown
func (s *Series) At(q Query, at time.Time, vars Vars) (bool, error) {
	answer, err := s.Ask(q, at, vars)
	return answer.Truth == True && err == nil, err
}

// Now is whether a rule is True of the newest bucket, as an alarm asks
func (s *Series) Now(q Query, vars Vars) (bool, error) {
	if s.Len() == 0 {
		return false, bound(s.Schema, vars, q)
	}
	return s.At(q, s.Time(s.Len()-1), vars)
}

// Newest is the time of the newest bucket that has its own value of a metric, and whether one has. A rule of
// glucose alone is asked there, so that it is measured by readings: time that passes with no reading does not make
// "glucose < 70 for 15m" true.
func (s *Series) Newest(metric string) (time.Time, bool) {
	newest := -1
	for _, k := range s.keys(metric, nil) {
		if entries := s.tracks[k].read(); len(entries) > 0 {
			newest = max(newest, entries[len(entries)-1].at)
		}
	}
	return s.Time(newest), newest >= 0
}

// Where is when each bucket a rule is True of starts, the oldest first
func (s *Series) Where(q Query, vars Vars) ([]time.Time, error) {
	matches, err := s.Matches(q, vars)
	var times []time.Time
	for _, match := range matches {
		times = append(times, match.At)
	}
	return times, err
}

// Match is a bucket a rule is True of: when it starts and, for a sequence, when the bucket of each of its steps
// does, so that what led to what can be shown. For a rule that is not a sequence, its one step is the bucket.
type Match struct {
	At    time.Time
	Steps []time.Time
}

// Matches are the buckets a rule is True of, the oldest first, each with its steps
func (s *Series) Matches(q Query, vars Vars) ([]Match, error) {
	if err := bound(s.Schema, vars, q); err != nil {
		return nil, err
	}
	var matches []Match
	for i := range s.length {
		steps := []int{i}
		if sequence, ok := q.(Seq); ok {
			steps, _ = sequence.match(s, i, vars)
		} else if truth, _ := q.eval(s, i, vars); truth != True {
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
	return matches, s.err
}

// Rule is a rule with the name of what it finds, as an alarm's type or a reason
type Rule struct {
	Name  string
	Query Query
}

// Rules are rules in the order they are asked: the first that is True of a bucket is the bucket's
type Rules []Rule

// queries are the rules' queries
func (r Rules) queries() []Query {
	queries := make([]Query, len(r))
	for i, rule := range r {
		queries[i] = rule.Query
	}
	return queries
}

// First is the name of the first rule that is True of the bucket a time is in, or "" with none. A rule that is
// Unknown is passed over, as one that is False is. It is an error if a variable any of the rules names has no
// value, whichever rule is the first.
func (r Rules) First(s *Series, at time.Time, vars Vars) (string, error) {
	if err := bound(s.Schema, vars, r.queries()...); err != nil {
		return "", err
	}
	for _, rule := range r {
		if is, err := s.At(rule.Query, at, vars); is || err != nil {
			return rule.Name, err
		}
	}
	return "", nil
}

// MustRules are the rules of names and strings, in pairs, in their order. It panics on a string that is not a rule,
// so is for rules written in the code.
func MustRules(pairs ...string) Rules {
	rules := Rules{}
	for i := 0; i+1 < len(pairs); i += 2 {
		query, err := Parse(pairs[i+1])
		if err != nil {
			panic(fmt.Sprintf("sugarql: rule %s: %v", pairs[i], err))
		}
		rules = append(rules, Rule{Name: pairs[i], Query: query})
	}
	return rules
}
