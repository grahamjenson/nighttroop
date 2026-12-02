package sugarql

import (
	"slices"
	"time"
)

// This file explains an answer: for each part of a rule, what it answered, the time it was asked at, the time it
// looked at, and the values it read. It is for a person who wants to see why a rule is true, false or unknown.

// Value is a value a part of a rule read: the metric, with its labels, the time it is of, and the value
type Value struct {
	Metric string
	At     time.Time
	Value  float64
}

// Part is a part of a rule and how it was answered
type Part struct {
	// Rule is the part, as a rule
	Rule string
	// Kind names what the part is: "value", "function", "window", "sequence", "at last", "and", "or" or "not"
	Kind string
	// Truth is the part's answer, and Missing the metrics it is unknown by
	Truth   Truth
	Missing []string
	// At is the time the part was asked at, and From and To the time it looked at, both of it
	At, From, To time.Time
	// Used are the values the part read to answer, the oldest first
	Used []Value
	// Parts are the parts in it. A window has its rule, asked at the time that decided the window or else at its
	// newest time; a sequence has each step, asked at the time the step was.
	Parts []*Part
	// Reached is false for a step of a sequence that no time was found for
	Reached bool
}

// Explain is a rule's answer at a time, as Ask gives it, with how each part of the rule was answered. It reads every
// metric the rule names, where Ask reads only those the answer needs.
func (s *Series) Explain(q Query, at time.Time, vars Vars) (*Part, error) {
	if err := bound(s.Schema, vars, q); err != nil {
		return nil, err
	}
	t := min(max(at.UnixMilli(), s.from), s.to)
	return s.explain(q, t, vars), s.err
}

// Points are every value a metric has in the series, of each of its labels, the oldest first
func (s *Series) Points(metric string) []Value {
	var values []Value
	for _, k := range s.keys(metric, nil) {
		values = append(values, s.used(k, s.from, s.to)...)
	}
	slices.SortStableFunc(values, func(a, b Value) int { return a.At.Compare(b.At) })
	return values
}

// used are a key's values from a time to another
func (s *Series) used(key string, first, last int64) []Value {
	var values []Value
	for _, e := range s.between(key, first, last) {
		values = append(values, Value{Metric: key, At: s.time(e.at), Value: e.value})
	}
	return values
}

func (s *Series) explain(q Query, t int64, vars Vars) *Part {
	truth, missing := q.eval(s, t, vars)
	part := &Part{Rule: q.String(), Truth: truth, Missing: missing, At: s.time(t), From: s.time(t), To: s.time(t), Reached: true}
	look := func(first, last int64) {
		part.From, part.To = s.time(max(first, s.from)), s.time(min(last, s.to))
	}
	switch q := q.(type) {
	case Is:
		part.Kind = "value"
		hold := int64(0)
		if q.Metric != Hour && s.kind(q.Metric) == State {
			hold = s.hold(q.Metric)
		}
		look(t-hold, t)
		if q.Metric == Hour {
			break
		}
		// A state is its newest value in its hold, and an event the value of the time itself
		for _, k := range s.keys(q.Metric, labels(q.Labels, q.LabelVars, vars)) {
			if values := s.used(k, t-hold, t); len(values) > 0 {
				part.Used = append(part.Used, values[len(values)-1])
			}
		}
	case Agg:
		part.Kind = "function"
		last, first := t-q.Offset.ms(vars), s.from
		if q.Range != (Span{}) {
			first = last - q.Range.ms(vars)
		}
		look(first, last)
		for _, k := range s.keys(q.Metric, labels(q.Labels, q.LabelVars, vars)) {
			values := s.used(k, first, last)
			// last reads the newest value only
			if q.Func == "last" && len(values) > 0 {
				values = values[len(values)-1:]
			}
			part.Used = append(part.Used, values...)
		}
	case Window:
		part.Kind = "window"
		n, first, last := q.Span.ms(vars), t, t
		if q.Dir != Next {
			first = t - n
		}
		if q.Dir != Back {
			last = t + n
		}
		if q.Quant == None && q.Dir == Back && n > 0 {
			first++
		}
		look(first, last)
		// The rule of the window is shown at the time that decided the window, or else at its newest time
		decides, shown := True, min(last, s.to)
		if q.Quant == All {
			decides = False
		}
		for _, point := range s.points(s.marks(q.Of, vars), max(first, s.from), min(last, s.to)) {
			if answer, _ := q.Of.eval(s, point, vars); answer == decides {
				shown = point
				break
			}
		}
		if max(first, s.from) <= min(last, s.to) {
			part.Parts = []*Part{s.explain(q.Of, shown, vars)}
			part.Used = part.Parts[0].Used
		}
		// A window of an event reads each of the events in it
		if is, ok := q.Of.(Is); ok && is.Metric != Hour && s.kind(is.Metric) == Event {
			part.Used = nil
			for _, k := range s.keys(is.Metric, labels(is.Labels, is.LabelVars, vars)) {
				part.Used = append(part.Used, s.used(k, first, last)...)
			}
		}
	case AtLast:
		part.Kind = "at last"
		newest := s.from - 1
		for _, k := range s.keys(q.Metric, nil) {
			if values := s.used(k, s.from, t); len(values) > 0 && values[len(values)-1].At.UnixMilli() > newest {
				newest, part.Used = values[len(values)-1].At.UnixMilli(), values[len(values)-1:]
			}
		}
		if newest >= s.from {
			look(newest, t)
			part.Parts = []*Part{s.explain(q.Of, newest, vars)}
		}
	case Not:
		part.Kind, part.Parts = "not", []*Part{s.explain(q.Of, t, vars)}
	case And:
		part.Kind = "and"
		for _, each := range q {
			part.Parts = append(part.Parts, s.explain(each, t, vars))
		}
	case Or:
		part.Kind = "or"
		for _, each := range q {
			part.Parts = append(part.Parts, s.explain(each, t, vars))
		}
	case Seq:
		part.Kind = "sequence"
		steps, _ := q.match(s, t, vars)
		end := t
		for n, step := range q.Then {
			end += step.Within.ms(vars)
			// A step with no time found for it is shown at the time of the first, as not reached
			at, reached := t, false
			if n+1 < len(steps) {
				at, reached = steps[n+1], true
			}
			then := s.explain(step.Of, at, vars)
			then.Reached = reached
			part.Parts = append(part.Parts, then)
		}
		look(t, end)
		if q.First != nil {
			part.Parts = append([]*Part{s.explain(q.First, t, vars)}, part.Parts...)
		}
		if q.Until != nil {
			part.Parts = append(part.Parts, s.explain(q.Until, t, vars))
		}
	}
	for _, each := range part.Parts {
		if part.Kind != "window" {
			part.Used = append(part.Used, each.Used...)
		}
	}
	slices.SortStableFunc(part.Used, func(a, b Value) int { return a.At.Compare(b.At) })
	part.Used = slices.Compact(part.Used)
	return part
}
