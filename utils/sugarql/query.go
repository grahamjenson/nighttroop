package sugarql

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Truth is a rule's answer at a time: True, False, or Unknown when a state it compares has no value, as glucose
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
// "glucose < $low" with Vars{"low": 70}. A variable where a rule has a length of time is in minutes, and one that is
// the value of a label is text: battery{device=$device} with Vars{"device": "phone"}. Every variable a rule names
// must have a value: asking a rule without one is an error (*VarsError), never a value assumed. A default is its
// caller's to give.
type Vars map[string]any

// number is the number a variable is, and whether it is one
func (v Vars) number(name string) (float64, bool) {
	switch value := v[name].(type) {
	case float64:
		return value, true
	case int:
		return float64(value), true
	case int64:
		return float64(value), true
	}
	return 0, false
}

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
			add(slices.Sorted(maps.Values(q.LabelVars))...)
		case Agg:
			add(q.Value.Var, q.Range.Var, q.Offset.Var, q.Ahead.Var)
			add(slices.Sorted(maps.Values(q.LabelVars))...)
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
				if why := typ.wrongValue(value); why != "" {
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

// Query is a rule: a question asked of a series at a time. Its String is the rule as a string, which Parse reads
// back to the same Query.
type Query interface {
	// eval is the rule's answer at a time, in milliseconds, and, when it is Unknown, the metrics it is unknown by
	eval(s *Series, at int64, vars Vars) (Truth, []string)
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
		value, _ = vars.number(n.Var)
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

// Span is a length of time of a rule: itself, or the minutes of the variable named
type Span struct {
	Length time.Duration
	Var    string
}

func (s Span) of(vars Vars) time.Duration {
	if s.Var != "" {
		minutes, _ := vars.number(s.Var)
		return time.Duration(minutes * float64(time.Minute))
	}
	return s.Length
}

func (s Span) ms(vars Vars) int64 { return s.of(vars).Milliseconds() }

func (s Span) String() string {
	if s.Var != "" {
		return "$" + s.Var
	}
	if s.Length%time.Hour == 0 && s.Length > 0 {
		return fmt.Sprintf("%dh", s.Length/time.Hour)
	}
	return fmt.Sprintf("%dm", s.Length/time.Minute)
}

// labels are the labels a rule asks of: those it names, and those whose values are its variables'
func labels(named, variables map[string]string, vars Vars) map[string]string {
	if len(variables) == 0 {
		return named
	}
	all := maps.Clone(named)
	if all == nil {
		all = map[string]string{}
	}
	for label, name := range variables {
		all[label], _ = vars[name].(string)
	}
	return all
}

// selector is a metric with its labels as a rule writes them: battery{device="phone"}, battery{device=$device}
func selector(metric string, named, variables map[string]string) string {
	if len(variables) == 0 {
		return key(metric, named)
	}
	var parts []string
	for _, label := range slices.Sorted(maps.Keys(named)) {
		parts = append(parts, label+`="`+named[label]+`"`)
	}
	for _, label := range slices.Sorted(maps.Keys(variables)) {
		parts = append(parts, label+"=$"+variables[label])
	}
	slices.Sort(parts)
	return metric + "{" + strings.Join(parts, ", ") + "}"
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

// Is asks about a metric at a time. An event is at the time it happened and no other; a state has the newest value
// it was given, for its hold after.
//
// With no Op it asks whether the metric is there: "carbs" is whether carbs were eaten at the time, "glucose_reading"
// whether a reading came at it, and "glucose" whether glucose has a value, a reading still standing. That is never
// Unknown, so "no glucose" is how a rule says there is no value to compare. With an Op it compares the value:
// "glucose < 70", "carbs <= 20". With no value to compare, an event's answer is False and a state's is Unknown.
//
// Two events are seldom at one time, to the millisecond, so a rule of two says how near they are: "carbs and
// insulin within 1m".
//
// With Labels it asks of the metrics that have them, as battery{device="phone"}; of several, it is true if it is of
// any. LabelVars are the labels whose value is a variable's, each with the variable's name: battery{device=$device}.
type Is struct {
	Metric    string
	Labels    map[string]string
	LabelVars map[string]string
	Op        string
	Value     Number
}

func (q Is) eval(s *Series, at int64, vars Vars) (Truth, []string) {
	any, known, hold := false, q.Op == "", int64(0)
	if s.kind(q.Metric) == State {
		hold = s.hold(q.Metric)
	}
	for _, k := range s.keys(q.Metric, labels(q.Labels, q.LabelVars, vars)) {
		if value, ok := s.value(k, at, hold); ok {
			any, known = any || q.Op == "" || compare(value, q.Op, q.Value.of(vars)), true
		}
	}
	return s.answer(q.Metric, any, known)
}

func (q Is) String() string {
	if q.Op == "" {
		return selector(q.Metric, q.Labels, q.LabelVars)
	}
	return selector(q.Metric, q.Labels, q.LabelVars) + " " + q.Op + " " + q.Value.String()
}

// Agg compares a function of the values a metric was given over a range, a state's as an event's: those of the
// Range up to the time, or all those of the series up to it with no Range. It is written as Prometheus writes it,
// and its functions have Prometheus's names:
//
//	delta(glucose[15m]) <= -15                the newest value less the oldest
//	max_over_time(glucose[30m]) < 70          also min_, avg_, sum_, count_ and last_over_time
//	count_over_time(glucose) > 0              with no range, all the values before
//	predict_linear(glucose[15m], 30m) < 70    what the metric will be the time Ahead, on the line through the range
//	extrapolate(glucose[15m], 30m) < 70       the same, on the line from the oldest value of the range to the newest
//	count_over_time(glucose_reading[10m] offset 5m) > 0    the range that ended the Offset before the time
//
// A count and a sum of no values are 0. Another function with no values, or delta, predict_linear and extrapolate with one, has
// no value: an event's answer is then False and a state's Unknown. Unlike Prometheus, a range has both its ends,
// delta is not stretched to the ends of the range, and predict_linear is the time Ahead of the newest value, not of
// the time it is asked at, so an answer changes only when a value comes into the range or goes out of it.
type Agg struct {
	Func      string
	Metric    string
	Labels    map[string]string
	LabelVars map[string]string
	Range     Span
	Offset    Span
	Ahead     Span
	Op        string
	Value     Number
}

func (q Agg) eval(s *Series, at int64, vars Vars) (Truth, []string) {
	at -= q.Offset.ms(vars)
	first := s.from
	if q.Range != (Span{}) {
		first = at - q.Range.ms(vars)
	}
	keys, any, known := s.keys(q.Metric, labels(q.Labels, q.LabelVars, vars)), false, false
	if len(keys) == 0 && (q.Func == "count_over_time" || q.Func == "sum_over_time") {
		return s.answer(q.Metric, compare(0, q.Op, q.Value.of(vars)), true)
	}
	for _, k := range keys {
		if value, ok := s.aggregate(q.Func, k, first, at, q.Ahead.of(vars)); ok {
			any, known = any || compare(value, q.Op, q.Value.of(vars)), true
		}
	}
	return s.answer(q.Metric, any, known)
}

// ahead is whether a function takes a time ahead after its range
func ahead(function string) bool { return function == "predict_linear" || function == "extrapolate" }

func (q Agg) String() string {
	text := q.Func + "(" + selector(q.Metric, q.Labels, q.LabelVars)
	if q.Range != (Span{}) {
		text += "[" + q.Range.String() + "]"
	}
	if q.Offset != (Span{}) {
		text += " offset " + q.Offset.String()
	}
	if ahead(q.Func) {
		text += ", " + q.Ahead.String()
	}
	return text + ") " + q.Op + " " + q.Value.String()
}

// The time a Window is of, from the time it is asked at: the Span before it (Back), the Span after it (Next), or
// both (Around). Each has the time itself and both its ends.
const (
	Back   = "back"
	Next   = "next"
	Around = "around"
)

// How much of a Window's time its rule is true at: some time (Any), every time (All) or no time (None)
const (
	Any  = "any"
	All  = "all"
	None = "none"
)

// Window asks a rule of the time near a time, and how much of it the rule is true at:
//
//	insulin in last 30m      Any, Back      insulin at the time or in the 30 minutes before
//	carbs in next 30m        Any, Next      carbs at the time or in the 30 minutes after
//	insulin within 15m       Any, Around    insulin 15 minutes or less before or after
//	glucose > 180 for 30m    All, Back      at every time of the last 30 minutes
//	no glucose for 20m       None, Back     for 20 minutes or more: at no time after 20 minutes before; also
//	                                        absent_over_time(glucose[20m])
//	no insulin within 30m    None, Around   at no time 30 minutes or less before or after
//
// A time at which the answer is Unknown leaves the window Unknown, unless another time decides it: one that is True
// for Any, False for All, True for None. The time the series does not have is left out, but All is Unknown without
// all of it: the series does not go back far enough to say.
//
// A window does not ask at every millisecond: a rule's answer changes only when a value it reads comes or stops
// standing, so it is asked at those times (see marks).
type Window struct {
	Of    Query
	Quant string
	Dir   string
	Span  Span
}

func (q Window) eval(s *Series, at int64, vars Vars) (Truth, []string) {
	n, first, last := q.Span.ms(vars), at, at
	if q.Dir != Next {
		first = at - n
	}
	if q.Dir != Back {
		last = at + n
	}
	// "no ... for" is for the Span or more: a value the Span before, to the millisecond, is that long ago
	if q.Quant == None && q.Dir == Back && n > 0 {
		first++
	}
	// Whether an event is in the window is found without asking at each time, however long the window is
	if is, ok := q.Of.(Is); ok && q.Quant != All && is.Metric != Hour && s.kind(is.Metric) == Event {
		found := false
		for _, k := range s.keys(is.Metric, labels(is.Labels, is.LabelVars, vars)) {
			for _, e := range s.between(k, first, last) {
				found = found || is.Op == "" || compare(e.value, is.Op, is.Value.of(vars))
			}
		}
		if found == (q.Quant == Any) {
			return True, nil
		}
		return False, nil
	}
	// What one time's answer decides the window by, and the window's answer when none does
	decides, decided, otherwise := True, True, False
	switch q.Quant {
	case All:
		decides, decided, otherwise = False, False, True
	case None:
		decided, otherwise = False, True
	}
	// Without all its time, All cannot be known true
	unknown := q.Quant == All && (first < s.from || last > s.to)
	var missing []string
	if unknown {
		missing = Metrics(q.Of)
	}
	for _, point := range s.points(s.marks(q.Of, vars), max(first, s.from), min(last, s.to)) {
		truth, by := q.Of.eval(s, point, vars)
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
// is true at a time its first step is true at, when each next step is true at the time of the step before it or in
// the step's Within after. With Until, no time between the first step's and the last step's is one that Until is
// true at: "insulin then carbs within 2h until glucose < 70". It is Unknown when it has no such steps but a step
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

func (q Seq) eval(s *Series, at int64, vars Vars) (Truth, []string) {
	steps, missing := q.match(s, at, vars)
	switch {
	case steps != nil:
		return True, nil
	case missing != nil:
		return Unknown, missing
	}
	return False, nil
}

// rests are the marks of the sequence from each of its steps after the first: when a step, with those after it,
// can start or stop being one the sequence goes on from
func (q Seq) rests(s *Series, vars Vars) []marks {
	rests := make([]marks, len(q.Then)+1)
	rests[len(q.Then)] = marks{}
	for n := len(q.Then) - 1; n >= 0; n-- {
		rests[n] = s.marks(q.Then[n].Of, vars)
		rests[n].add(rests[n+1], 0)
		if n+1 < len(q.Then) {
			rests[n].add(rests[n+1], -q.Then[n+1].Within.ms(vars))
		}
	}
	return rests
}

// match is the time of each step of the sequence that starts at a time, the earliest of each, or nil when it does
// not start there, with the metrics a step that could have been one is unknown by
func (q Seq) match(s *Series, at int64, vars Vars) ([]int64, []string) {
	if q.First == nil {
		return nil, nil
	}
	first, missing := q.First.eval(s, at, vars)
	if first != True {
		return nil, missing
	}
	// The last step is no later than the first time after the first step's that Until is true at
	limit := at
	for _, step := range q.Then {
		limit += step.Within.ms(vars)
	}
	limit = min(limit, s.to)
	if q.Until != nil {
		for _, point := range s.points(s.marks(q.Until, vars), at+1, limit) {
			truth, by := q.Until.eval(s, point, vars)
			if missing = union(missing, by); truth == True {
				limit = point
				break
			}
		}
	}
	// A step that was tried at a time and did not lead to the last step is not tried there again
	type try struct {
		step int
		at   int64
	}
	rests, failed := q.rests(s, vars), map[try]bool{}
	var from func(step int, path []int64) []int64
	from = func(step int, path []int64) []int64 {
		if step == len(q.Then) {
			return path
		}
		before := path[len(path)-1]
		for _, point := range s.points(rests[step], before, min(before+q.Then[step].Within.ms(vars), limit)) {
			if failed[try{step, point}] {
				continue
			}
			truth, by := q.Then[step].Of.eval(s, point, vars)
			if missing = union(missing, by); truth == True {
				if found := from(step+1, append(path, point)); found != nil {
					return found
				}
			}
			failed[try{step, point}] = true
		}
		return nil
	}
	if steps := from(0, []int64{at}); steps != nil {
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
	case And, Or, Seq, Not:
		return "(" + q.String() + ")"
	}
	return q.String()
}

// Possibly is True where its rule is True or Unknown: where the rule cannot be said to be False. A rule says with it
// what to do when a value it needs is not there: "possibly(glucose < 70 for 15m)" is true unless glucose is known to
// have been 70 or more at some time of the 15 minutes.
type Possibly struct{ Of Query }

func (q Possibly) eval(s *Series, at int64, vars Vars) (Truth, []string) {
	if truth, _ := q.Of.eval(s, at, vars); truth == False {
		return False, nil
	}
	return True, nil
}

func (q Possibly) String() string { return "possibly(" + q.Of.String() + ")" }

// AtLast asks a rule at the time of the newest value of a metric, at or before the time it is asked at: "glucose <
// 70 for 15m at last glucose_reading" is measured by readings, so time that passes with no reading does not make it
// true, and does not stop it. With no value of the metric it is False.
type AtLast struct {
	Of     Query
	Metric string
}

func (q AtLast) eval(s *Series, at int64, vars Vars) (Truth, []string) {
	newest, has := int64(0), false
	for _, k := range s.keys(q.Metric, nil) {
		entries := s.tracks[k].read()
		if n := from(entries, at+1) - 1; n >= 0 && (!has || entries[n].at > newest) {
			newest, has = entries[n].at, true
		}
	}
	if !has {
		return False, nil
	}
	return q.Of.eval(s, newest, vars)
}

func (q AtLast) String() string { return sub(q.Of) + " at last " + q.Metric }

// And is True at a time that every one of its rules is True at, and Or at one that any is, in Kleene's logic (see
// Truth). Not is True at a time its rule is False at, and Unknown at one it is Unknown at.
type (
	And []Query
	Or  []Query
	Not struct{ Of Query }
)

// kleene joins rules' answers: decides is the answer of one rule that is the answer of them all (False for and,
// True for or), and otherwise the answer when every rule's is the other
func kleene(rules []Query, s *Series, at int64, vars Vars, decides, otherwise Truth) (Truth, []string) {
	var missing []string
	unknown := false
	for _, each := range rules {
		truth, by := each.eval(s, at, vars)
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

func (q And) eval(s *Series, at int64, vars Vars) (Truth, []string) {
	return kleene(q, s, at, vars, False, True)
}

func (q Or) eval(s *Series, at int64, vars Vars) (Truth, []string) {
	return kleene(q, s, at, vars, True, False)
}

func (q Not) eval(s *Series, at int64, vars Vars) (Truth, []string) {
	truth, missing := q.Of.eval(s, at, vars)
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
	case Is, Agg, Possibly:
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
		case And, Or, Not, Window, Seq, AtLast:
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
	case AtLast:
		visit(q.Of, each)
	case Possibly:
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
		case AtLast:
			name = q.Metric
		}
		if name != "" && name != Hour {
			metrics = union(metrics, []string{name})
		}
	})
	return metrics
}

// marks are a rule's marks: for each metric it reads, how long after a value of the metric its answer can change
func (s *Series) marks(q Query, vars Vars) marks {
	m := marks{}
	switch q := q.(type) {
	case Is:
		m[q.Metric] = []int64{0}
		if q.Metric != Hour && s.kind(q.Metric) == State {
			m[q.Metric] = []int64{0, s.hold(q.Metric)}
		}
	case Agg:
		offset := q.Offset.ms(vars)
		m[q.Metric] = []int64{offset}
		if q.Range != (Span{}) {
			m[q.Metric] = []int64{offset, offset + q.Range.ms(vars)}
		}
	case Not:
		return s.marks(q.Of, vars)
	case Possibly:
		return s.marks(q.Of, vars)
	case AtLast:
		// Its answer changes only when a value of its metric comes
		m[q.Metric] = []int64{0}
	case And:
		for _, part := range q {
			m.add(s.marks(part, vars), 0)
		}
	case Or:
		return s.marks(And(q), vars)
	case Window:
		of, n := s.marks(q.Of, vars), q.Span.ms(vars)
		m.add(of, 0)
		if q.Dir != Next {
			m.add(of, n)
		}
		if q.Dir != Back {
			m.add(of, -n)
		}
	case Seq:
		if q.First == nil {
			return m
		}
		m, after := s.marks(q.First, vars), int64(0)
		until := marks{}
		if q.Until != nil {
			until = s.marks(q.Until, vars)
		}
		m.add(until, 0)
		if rests := q.rests(s, vars); len(q.Then) > 0 {
			m.add(rests[0], 0)
			m.add(rests[0], -q.Then[0].Within.ms(vars))
		}
		for _, step := range q.Then {
			after += step.Within.ms(vars)
			m.add(until, -after)
		}
		return m
	}
	return m
}

// Whole is the Reach of a rule that reads every value before the time it is asked at, as count_over_time(glucose)
const Whole = time.Duration(math.MaxInt64)

// Reach is how far a rule reads from the time it is asked at: back before it and ahead after it. A check that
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
		return q.Range.of(vars) + q.Offset.of(vars), 0
	case Not:
		return reach(q.Of, vars)
	case Possibly:
		return reach(q.Of, vars)
	case AtLast:
		return Whole, 0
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

// Answer is a rule's answer at a time, and when it is Unknown, the metrics it is unknown by: those with no value
// that the answer needs
type Answer struct {
	Truth   Truth
	Missing []string
}

// Ask is a rule's answer at a time. It is Unknown at a time the series does not have. It is an error if a variable
// the rule names has no value, or if a metric it read could not be loaded; so are the other ways to ask a rule.
func (s *Series) Ask(q Query, at time.Time, vars Vars) (Answer, error) {
	if err := bound(s.Schema, vars, q); err != nil {
		return Answer{Truth: Unknown}, err
	}
	t := at.UnixMilli()
	if t < s.from || t > s.to {
		return Answer{Truth: Unknown, Missing: Metrics(q)}, nil
	}
	truth, missing := q.eval(s, t, vars)
	return Answer{Truth: truth, Missing: missing}, s.err
}

// At is whether a rule is True at a time: not when it is False or Unknown
func (s *Series) At(q Query, at time.Time, vars Vars) (bool, error) {
	answer, err := s.Ask(q, at, vars)
	return answer.Truth == True && err == nil, err
}

// Now is whether a rule is True at the end of the series, as an alarm asks
func (s *Series) Now(q Query, vars Vars) (bool, error) {
	return s.At(q, s.To(), vars)
}

// Newest is the time of the newest value of a metric, and whether it has one. A rule of glucose alone is asked
// there, so that it is measured by readings: time that passes with no reading does not make "glucose < 70 for 15m"
// true.
func (s *Series) Newest(metric string) (time.Time, bool) {
	newest, has := int64(0), false
	for _, k := range s.keys(metric, nil) {
		if entries := s.tracks[k].read(); len(entries) > 0 && (!has || entries[len(entries)-1].at > newest) {
			newest, has = entries[len(entries)-1].at, true
		}
	}
	return s.time(newest), has
}

// Where is each time a rule starts to be True, the oldest first
func (s *Series) Where(q Query, vars Vars) ([]time.Time, error) {
	matches, err := s.Matches(q, vars)
	var times []time.Time
	for _, match := range matches {
		times = append(times, match.At)
	}
	return times, err
}

// Match is a time a rule starts to be True and, for a sequence, the time of each of its steps, so that what led to
// what can be shown. For a rule that is not a sequence, its one step is the time.
type Match struct {
	At    time.Time
	Steps []time.Time
}

// Matches are the times a rule starts to be True, the oldest first, each with its steps. A rule that stays True is
// one match, at the time it started.
func (s *Series) Matches(q Query, vars Vars) ([]Match, error) {
	if err := bound(s.Schema, vars, q); err != nil {
		return nil, err
	}
	var matches []Match
	was := False
	for _, point := range s.points(s.marks(q, vars), s.from, s.to) {
		truth, _ := q.eval(s, point, vars)
		if truth == True && was != True {
			match, steps := Match{At: s.time(point)}, []int64{point}
			if sequence, ok := q.(Seq); ok {
				steps, _ = sequence.match(s, point, vars)
			}
			for _, step := range steps {
				match.Steps = append(match.Steps, s.time(step))
			}
			matches = append(matches, match)
		}
		was = truth
	}
	return matches, s.err
}

// Rule is a rule with the name of what it finds, as an alarm's type or a reason
type Rule struct {
	Name  string
	Query Query
}

// Rules are rules in the order they are asked: the first that is True at a time is the time's
type Rules []Rule

// queries are the rules' queries
func (r Rules) queries() []Query {
	queries := make([]Query, len(r))
	for i, rule := range r {
		queries[i] = rule.Query
	}
	return queries
}

// First is the name of the first rule that is True at a time, or "" with none. A rule that is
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

// MustParse is the rule of a string. It panics on a string that is not a rule, so is for a rule written in the code.
func MustParse(text string) Query {
	query, err := Parse(text)
	if err != nil {
		panic(fmt.Sprintf("sugarql: rule %q: %v", text, err))
	}
	return query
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
