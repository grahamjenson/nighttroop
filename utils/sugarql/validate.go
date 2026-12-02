package sugarql

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Issue is one thing wrong with a rule a person wrote, to show them beside it: a Code that names the kind of thing,
// for a message in their language; a Message in English; and At, the character the Text that is wrong starts at,
// from 0, to mark it. The codes are "syntax" and "unknown_function" (see SyntaxError), "unknown_metric",
// "unknown_variable", "unknown_type", "type_conflict", "out_of_range", "span_too_long", "no_range", "too_costly" and
// "never_known".
type Issue struct {
	Code    string
	Message string
	At      int
	Text    string
}

// Check is what a rule a person wrote is checked against: the Metrics it can ask of, the Vars it can name, the
// values a person gave its variables, the longest length of time, MaxSpan, it can have, and the most it can cost
// to ask, MaxCost (see Cost). Each number of the rule, and each value, must be one of its type (see Type). A nil Metrics or
// Vars, or no MaxSpan or MaxCost, is not checked. With a MaxSpan, a function must have a range: one with none reads
// the whole series. The issues are in the order they are in the string.
type Check struct {
	Metrics Schema
	Vars    []string
	// Values are the values a person gave the rule's variables, each checked against its variable's type. A
	// variable with none here is not checked: it has a value when the rule is asked.
	Values  Vars
	MaxSpan time.Duration
	MaxCost int
}

// Cost is the most minutes of data a rule looks at when it is asked at one time: what a check of it costs. A window
// looks at each of its minutes, so a window of a window costs the two multiplied: "(glucose > 180 for 24h) for 24h"
// is 2 million. A length of time that is a variable is as long as vars says, or as long as longest when vars does
// not say; a function with no range is as long as longest too.
func Cost(q Query, vars Vars, longest time.Duration) int {
	minutes := func(s Span) int {
		if _, ok := vars[s.Var]; s == (Span{}) || s.Var != "" && !ok {
			return int(longest/time.Minute) + 1
		}
		return int(s.of(vars)/time.Minute) + 1
	}
	switch q := q.(type) {
	case Agg:
		return minutes(q.Range)
	case Not:
		return Cost(q.Of, vars, longest)
	case AtLast:
		return Cost(q.Of, vars, longest)
	case Possibly:
		return Cost(q.Of, vars, longest)
	case And:
		total := 0
		for _, part := range q {
			total += Cost(part, vars, longest)
		}
		return total
	case Or:
		return Cost(And(q), vars, longest)
	case Window:
		n := minutes(q.Span)
		if q.Dir == Around {
			n = 2*n - 1
		}
		return n * Cost(q.Of, vars, longest)
	case Seq:
		// Each step can be at any time from the first step's to the end of its own time, and so can the until
		total, reach := Cost(q.First, vars, longest), 1
		for _, step := range q.Then {
			reach += minutes(step.Within) - 1
			total += reach * Cost(step.Of, vars, longest)
		}
		if q.Until != nil {
			total += reach * Cost(q.Until, vars, longest)
		}
		return total
	}
	return 1
}

// Validate reads a rule a person wrote and says everything wrong with it. A string that is not a rule has one
// issue, where it stops being one, and no Query. A rule that reads has an issue for each metric that is not one,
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
	// A variable that is a label's value is one a person can name, and text
	labelled := func(variables map[string]string) {
		for _, variable := range slices.Sorted(maps.Values(variables)) {
			number(Number{Var: variable})
			if value, given := check.Values[variable]; given && Text.wrongValue(value) != "" {
				add("out_of_range", "$"+variable, "$%s of %s", variable, Text.wrongValue(value))
			}
		}
	}
	name := func(metric string) {
		if _, ok := check.Metrics[metric]; check.Metrics != nil && !ok && metric != Hour {
			known := []string{Hour}
			for metric := range check.Metrics {
				known = append(known, metric)
			}
			add("unknown_metric", metric, "%q is not a metric: use %s", metric, list(known, ""))
		}
	}
	visit(query, func(q Query) {
		switch q := q.(type) {
		case Is:
			name(q.Metric)
			number(q.Value)
			labelled(q.LabelVars)
		case Agg:
			name(q.Metric)
			number(q.Value)
			labelled(q.LabelVars)
			span(q.Range)
			span(q.Offset)
			span(q.Ahead)
			if check.MaxSpan > 0 && q.Range == (Span{}) {
				add("no_range", q.Func, "%s needs a range, as %s(%s[1h]): a rule looks at most %s", q.Func, q.Func, q.Metric, Span{Length: check.MaxSpan})
			}
			if (q.Func == "delta" || ahead(q.Func)) && q.Range.Var == "" && q.Range != (Span{}) && q.Range.Length < time.Minute {
				add("never_known", q.Func, "%s needs 2 values, and a range of %s has 1", q.Func, q.Range)
			}
		case AtLast:
			name(q.Metric)
		case Window:
			span(q.Span)
		case Seq:
			for _, step := range q.Then {
				span(step.Within)
			}
		}
	})
	// Each number is one of its type, and each variable is of one type: the one it states, or what it is compared
	// with
	schema, of := check.Metrics, map[string]string{}
	if schema == nil {
		schema = Catalog
	}
	for _, n := range numbers(query, schema) {
		typ, part := n.typ, "$"+n.number.Var
		if n.stated != "" {
			if part += "::" + n.stated; typ != "number" && typ != n.stated {
				add("type_conflict", part, "$%s is compared as %s, not %s", n.number.Var, typ, n.stated)
				continue
			}
			typ = n.stated
		}
		switch value, given := check.Values[n.number.Var]; {
		case n.number.Negative && !Types[typ].Signed:
			add("out_of_range", "-", "%s is not less than 0", typ)
		case n.number.Var == "":
			if why := Types[typ].wrong(n.number.Value); why != "" && typ != "minutes" {
				add("out_of_range", strconv.FormatFloat(n.number.Value, 'f', -1, 64), "%s", why)
			}
		case of[n.number.Var] != "" && of[n.number.Var] != typ:
			add("type_conflict", part, "$%s is compared as %s and as %s: use two variables", n.number.Var, of[n.number.Var], typ)
		case given && Types[typ].wrongValue(value) != "":
			add("out_of_range", part, "$%s of %s", n.number.Var, Types[typ].wrongValue(value))
		}
		if n.number.Var != "" && of[n.number.Var] == "" {
			of[n.number.Var] = typ
		}
	}
	if cost := Cost(query, nil, max(check.MaxSpan, Hold)); check.MaxCost > 0 && cost > check.MaxCost {
		add("too_costly", "", "the rule looks at %d minutes of data each time it is asked, and can look at %d: use shorter times, or fewer windows inside windows", cost, check.MaxCost)
	}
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
