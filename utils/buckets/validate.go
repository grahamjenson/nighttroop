package buckets

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Issue is one thing wrong with a rule a person wrote, to show them beside it: a Code that names the kind of thing,
// for a message in their language; a Message in English; and At, the character the Text that is wrong starts at,
// from 0, to mark it. The codes are "syntax" and "unknown_function" (see SyntaxError), "unknown_signal",
// "unknown_variable", "span_too_long" and "never_known".
type Issue struct {
	Code    string
	Message string
	At      int
	Text    string
}

// Check is what a rule a person wrote is checked against: the Signals it can ask of, the Vars it can name, and the
// longest length of time, MaxSpan, it can have. The issues are in the order they are in the string. A nil Signals or Vars, or no MaxSpan, is not checked.
type Check struct {
	Signals Schema
	Vars    []string
	MaxSpan time.Duration
}

// Validate reads a rule a person wrote and says everything wrong with it. A string that is not a rule has one
// issue, where it stops being one, and no Query. A rule that reads has an issue for each signal that is not one,
// each variable that is not one, and each length of time over MaxSpan; and for each comparison that can never be
// known: a function with a range shorter than the 2 values it needs. With no issues the Query is the rule.
func Validate(text string, check Check) (Query, []Issue) {
	query, p, err := parse(text)
	if err != nil {
		return nil, []Issue{{Code: err.Code, Message: err.Message, At: err.At, Text: err.Text}}
	}
	var issues []Issue
	// where is the first place a part is in the string
	where := func(part string) int {
		if i := slices.Index(p.parts, part); i >= 0 {
			return p.starts[i]
		}
		return 0
	}
	add := func(code, part, format string, args ...any) {
		issue := Issue{Code: code, Message: fmt.Sprintf(format, args...), At: where(part), Text: part}
		if !slices.Contains(issues, issue) {
			issues = append(issues, issue)
		}
	}
	number := func(n Number) {
		if check.Vars != nil && n.Var != "" && !slices.Contains(check.Vars, n.Var) {
			add("unknown_variable", "$"+n.Var, "$%s is not a variable: use %s", n.Var, list(check.Vars, "$"))
		}
	}
	span := func(s Span) {
		number(Number{Var: s.Var})
		if check.MaxSpan > 0 && s.Var == "" && s.Length > check.MaxSpan {
			// The part that is this long, as it was written: 2d for 48h
			written := ""
			for at := range p.parts {
				if read, err := (&parser{parts: p.parts, starts: p.starts, at: at}).span(); err == nil && read == s {
					written = p.parts[at]
					break
				}
			}
			add("span_too_long", written, "%s is too long: a rule looks at most %s", s, Span{Length: check.MaxSpan})
		}
	}
	name := func(signal string) {
		if _, ok := check.Signals[signal]; check.Signals != nil && !ok && signal != Hour {
			known := []string{Hour}
			for signal := range check.Signals {
				known = append(known, signal)
			}
			add("unknown_signal", signal, "%q is not a signal: use %s", signal, list(known, ""))
		}
	}
	visit(query, func(q Query) {
		switch q := q.(type) {
		case Is:
			name(q.Signal)
			number(q.Value)
		case Missing:
			name(q.Signal)
		case Agg:
			name(q.Signal)
			number(q.Value)
			span(q.Range)
			span(q.Ahead)
			if (q.Func == "delta" || q.Func == "predict_linear") && q.Range.Var == "" && q.Range != (Span{}) && q.Range.Length < Step {
				add("never_known", q.Func, "%s needs 2 values, and a range of %s has 1", q.Func, q.Range)
			}
		case Window:
			span(q.Span)
		case Seq:
			for _, step := range q.Then {
				span(step.Within)
			}
		}
	})
	if issues != nil {
		slices.SortStableFunc(issues, func(a, b Issue) int { return a.At - b.At })
		return nil, issues
	}
	return query, nil
}

// list is names in order, each with a mark before it, to say what a person can use
func list(names []string, mark string) string {
	names = slices.Clone(names)
	slices.Sort(names)
	return mark + strings.Join(names, ", "+mark)
}
