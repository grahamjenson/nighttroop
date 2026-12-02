package sugarql

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// maxRule is the longest string that is read as a rule, maxDepth how deep its brackets go, and maxSteps how many
// steps a sequence has
const (
	maxRule  = 1000
	maxDepth = 20
	maxSteps = 8
)

// tokens are the parts of a rule's string: a length of time as 20m, a number, a variable as $low, a name, a label's
// value in quotes, an operator, a bracket or a comma
var tokens = regexp.MustCompile(`^\s*(\d+(?:\.\d+)?[mhd]\b|\d+(?:\.\d+)?|\$[a-z_][a-z0-9_]*(?:::[a-z_]*)?|[a-z_][a-z0-9_.]*|"[^"]*"|<=|>=|!=|[<>=(),{}\[\]-])`)

// functions are the functions of Agg, and words the words of a rule, which no metric is named
var (
	functions = []string{"last_over_time", "sum_over_time", "count_over_time", "min_over_time", "max_over_time", "avg_over_time",
		"delta", "predict_linear", "extrapolate", "absent_over_time"}
	words     = []string{"and", "or", "not", "no", "then", "until", "within", "for", "in", "last", "next", "at"}
	operators = []string{"<", "<=", ">", ">=", "=", "!="}
)

// SyntaxError is why a string is not a rule, and where: At is the character its Text, the part that is wrong, starts
// at, from 0, and is the string's length when the rule ends too soon. Its Code is "syntax", or "unknown_function"
// for a name with a bracket after it that is no function.
type SyntaxError struct {
	Code    string
	Message string
	At      int
	Text    string
}

func (e *SyntaxError) Error() string {
	return fmt.Sprintf("%s (at character %d)", e.Message, e.At+1)
}

type parser struct {
	parts []string
	// starts is where each part starts in the string, and end the string's length
	starts []int
	end    int
	at     int
	depth  int
}

// Parse reads a rule from its string:
//
//	rule   = part { "or" part }
//	part   = step { "and" step }
//	step   = term { "then" term "within" span } [ "until" term ]        a sequence, see Seq
//	term   = "not" term | ["no"] ask [window]
//	ask    = "(" rule ")" | metric [op number] | function "(" metric ["[" span "]"] ")" op number
//	         | ("predict_linear" | "extrapolate") "(" metric "[" span "]" "," span ")" op number | "absent_over_time" "(" metric "[" span "]" ")"
//	metric = name [ "{" label "=" "\"value\"" { "," ... } "}" ]
//	window = "within" span | "in" "last" span | "in" "next" span | "for" span
//	span   = 20m, 2h, 1d or $variable (minutes)
//	number = 70, 5.5, $variable or $variable::type, each with "-" before it or not (see Type)
//
// "and" joins before "or", and brackets group: "a and (b or c)". See Is, Agg, Window and Seq for what each
// asks. The error of a string that is not a rule is a *SyntaxError, which says where. Parse does not know which
// metrics and variables there are: Validate checks a rule a person wrote against them.
func Parse(text string) (Query, error) {
	query, _, err := parse(text)
	if err != nil {
		return nil, err
	}
	return query, nil
}

// parse is Parse, with the parser it read the string with, for its parts and where they are
func parse(text string) (Query, *parser, *SyntaxError) {
	p := &parser{end: len(text)}
	if len(text) > maxRule {
		return nil, p, &SyntaxError{Code: "syntax", Message: fmt.Sprintf("a rule is at most %d characters", maxRule), At: maxRule}
	}
	for rest, at := strings.ToLower(text), 0; strings.TrimSpace(rest) != ""; {
		found := tokens.FindStringSubmatchIndex(rest)
		if found == nil {
			at += len(rest) - len(strings.TrimLeft(rest, " \t\r\n"))
			return nil, p, &SyntaxError{Code: "syntax", Message: fmt.Sprintf("cannot read %q", strings.TrimSpace(rest)), At: at, Text: strings.TrimSpace(rest)}
		}
		p.parts, p.starts = append(p.parts, rest[found[2]:found[3]]), append(p.starts, at+found[2])
		rest, at = rest[found[1]:], at+found[1]
	}
	query, err := p.rule()
	if err == nil && p.at < len(p.parts) {
		err = p.fail(0, "%q is not expected", p.peek())
	}
	if err != nil {
		return nil, p, err
	}
	return query, p, nil
}

// fail is an error at the part that is back parts before the next one, or at the string's end
func (p *parser) fail(back int, format string, args ...any) *SyntaxError {
	err := &SyntaxError{Code: "syntax", Message: fmt.Sprintf(format, args...), At: p.end}
	if i := p.at - back; i >= 0 && i < len(p.parts) {
		err.At, err.Text = p.starts[i], p.parts[i]
	}
	return err
}

func (p *parser) peek() string {
	if p.at < len(p.parts) {
		return p.parts[p.at]
	}
	return ""
}

// next is the next part, moved past
func (p *parser) next() string {
	text := p.peek()
	p.at++
	return text
}

// take moves past the next part if it is the word, and says whether it was
func (p *parser) take(word string) bool {
	if p.peek() == word {
		p.at++
		return true
	}
	return false
}

func (p *parser) expect(word string) *SyntaxError {
	if !p.take(word) {
		return p.fail(0, "%q is expected, not %q", word, p.peek())
	}
	return nil
}

// list reads rules with a word between them, one rule alone as itself
func (p *parser) list(word string, each func() (Query, *SyntaxError), all func([]Query) Query) (Query, *SyntaxError) {
	first, err := each()
	if err != nil {
		return nil, err
	}
	rules := []Query{first}
	for p.take(word) {
		next, err := each()
		if err != nil {
			return nil, err
		}
		rules = append(rules, next)
	}
	if len(rules) == 1 {
		return first, nil
	}
	return all(rules), nil
}

func (p *parser) rule() (Query, *SyntaxError) {
	return p.list("or", p.part, func(rules []Query) Query { return Or(rules) })
}

func (p *parser) part() (Query, *SyntaxError) {
	return p.list("and", p.step, func(rules []Query) Query { return And(rules) })
}

func (p *parser) step() (Query, *SyntaxError) {
	first, err := p.term(true)
	if err != nil || p.peek() != "then" {
		return first, err
	}
	sequence := Seq{First: first}
	for p.take("then") {
		step := Then{}
		if step.Of, err = p.term(false); err != nil {
			return nil, err
		}
		if err = p.expect("within"); err != nil {
			return nil, err
		}
		if step.Within, err = p.span(); err != nil {
			return nil, err
		}
		if sequence.Then = append(sequence.Then, step); len(sequence.Then) >= maxSteps {
			return nil, p.fail(1, "a sequence has at most %d steps", maxSteps)
		}
	}
	if p.take("until") {
		if sequence.Until, err = p.term(true); err != nil {
			return nil, err
		}
	}
	return sequence, nil
}

// term reads an ask with its window, and "at last" and a metric after it: the rule is then asked at the newest
// value of the metric
func (p *parser) term(window bool) (Query, *SyntaxError) {
	query, err := p.windowed(window)
	for err == nil && p.take("at") {
		if err = p.expect("last"); err != nil {
			break
		}
		name := p.next()
		if !metric(name) {
			return nil, p.fail(1, "%q is not a metric", name)
		}
		query = AtLast{Of: query, Metric: name}
	}
	if err != nil {
		return nil, err
	}
	return query, nil
}

// windowed reads an ask, with "no" or "not" before it and a window after it. After "then" the window is not read:
// its "within" is the "then"'s.
func (p *parser) windowed(window bool) (Query, *SyntaxError) {
	if p.take("not") {
		of, err := p.term(window)
		if err != nil {
			return nil, err
		}
		return Not{Of: of}, nil
	}
	no := p.take("no")
	query, err := p.ask()
	if err != nil {
		return nil, err
	}
	quant, dir := Any, ""
	switch {
	case !window:
	case p.take("within"):
		dir = Around
	case p.take("for"):
		quant, dir = All, Back
	case p.take("in"):
		if dir = Back; !p.take("last") {
			if dir = Next; !p.take("next") {
				return nil, p.fail(0, `"last" or "next" is expected after "in", not %q`, p.peek())
			}
		}
	}
	if dir == "" {
		if no {
			return Not{Of: query}, nil
		}
		return query, nil
	}
	if no {
		quant = None
	}
	span, err := p.span()
	if err != nil {
		return nil, err
	}
	return Window{Of: query, Quant: quant, Dir: dir, Span: span}, nil
}

func (p *parser) ask() (Query, *SyntaxError) {
	// possibly(rule): the rule, true where it is unknown too
	if p.peek() == "possibly" && p.at+1 < len(p.parts) && p.parts[p.at+1] == "(" {
		p.at++
		of, err := p.ask()
		if err != nil {
			return nil, err
		}
		return Possibly{Of: of}, nil
	}
	if p.take("(") {
		if p.depth++; p.depth > maxDepth {
			return nil, p.fail(1, "a rule's brackets are at most %d deep", maxDepth)
		}
		query, err := p.rule()
		if err != nil {
			return nil, err
		}
		p.depth--
		if err := p.expect(")"); err != nil {
			return nil, err
		}
		return query, nil
	}
	if p.at+1 < len(p.parts) && p.parts[p.at+1] == "(" && metric(p.peek()) {
		name := p.next()
		p.at++
		if !slices.Contains(functions, name) {
			err := p.fail(2, "%q is not a function", name)
			err.Code = "unknown_function"
			return nil, err
		}
		return p.function(name)
	}
	is := Is{}
	var err *SyntaxError
	if is.Metric, is.Labels, is.LabelVars, err = p.selector(); err != nil {
		return nil, err
	}
	if slices.Contains(operators, p.peek()) {
		is.Op = p.next()
		if is.Value, err = p.number(); err != nil {
			return nil, err
		}
	}
	return is, nil
}

// function reads a function of a metric over a range, after its name and its bracket
func (p *parser) function(name string) (Query, *SyntaxError) {
	agg := Agg{Func: name}
	var err *SyntaxError
	if agg.Metric, agg.Labels, agg.LabelVars, err = p.selector(); err != nil {
		return nil, err
	}
	if p.take("[") {
		if agg.Range, err = p.span(); err == nil {
			err = p.expect("]")
		}
	} else if ahead(name) || name == "absent_over_time" {
		err = p.fail(0, "%s needs a range, as %s[15m]", name, agg.Metric)
	}
	if err == nil && p.take("offset") {
		agg.Offset, err = p.span()
	}
	if err == nil && ahead(name) {
		if err = p.expect(","); err == nil {
			agg.Ahead, err = p.span()
		}
	}
	if err == nil {
		err = p.expect(")")
	}
	if err != nil {
		return nil, err
	}
	// Prometheus's way to say that a metric has no value in a range
	if name == "absent_over_time" {
		return Window{Of: Is{Metric: agg.Metric, Labels: agg.Labels, LabelVars: agg.LabelVars}, Quant: None, Dir: Back, Span: agg.Range}, nil
	}
	if agg.Op = p.peek(); !slices.Contains(operators, agg.Op) {
		return nil, p.fail(0, "an operator is expected after %s(...), not %q", name, agg.Op)
	}
	p.at++
	if agg.Value, err = p.number(); err != nil {
		return nil, err
	}
	return agg, nil
}

// selector reads a metric's name and, in curly brackets, the labels it must have: battery{device="phone"}
func (p *parser) selector() (string, map[string]string, map[string]string, *SyntaxError) {
	name := p.next()
	if !metric(name) {
		return "", nil, nil, p.fail(1, "%q is not a metric", name)
	}
	if !p.take("{") {
		return name, nil, nil, nil
	}
	var labels, variables map[string]string
	for {
		label := p.next()
		if !metric(label) {
			return "", nil, nil, p.fail(1, "%q is not a label", label)
		}
		if err := p.expect("="); err != nil {
			return "", nil, nil, err
		}
		switch value := p.next(); {
		case len(value) > 1 && value[0] == '$' && !strings.Contains(value, "::"):
			if variables == nil {
				variables = map[string]string{}
			}
			variables[label] = value[1:]
		case len(value) < 2 || value[0] != '"':
			return "", nil, nil, p.fail(1, "a label's value is expected in quotes or as a variable, not %q", value)
		default:
			if labels == nil {
				labels = map[string]string{}
			}
			labels[label] = value[1 : len(value)-1]
		}
		if !p.take(",") {
			if err := p.expect("}"); err != nil {
				return "", nil, nil, err
			}
			return name, labels, variables, nil
		}
	}
}

// metric is whether a part of a rule can name a metric: a name that is not one of a rule's words
func metric(name string) bool {
	return name != "" && (name[0] == '_' || name[0] >= 'a' && name[0] <= 'z') && !slices.Contains(words, name)
}

func (p *parser) number() (Number, *SyntaxError) {
	number := Number{Negative: p.take("-")}
	text := p.next()
	if strings.HasPrefix(text, "$") {
		number.Var, number.Type, _ = strings.Cut(text[1:], "::")
		if _, ok := Types[number.Type]; !ok && strings.Contains(text, "::") {
			err := p.fail(1, "%q is not a type: use %s", number.Type, list(slices.Collect(maps.Keys(Types)), ""))
			err.Code = "unknown_type"
			return number, err
		}
		return number, nil
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return number, p.fail(1, "a number is expected, not %q", text)
	}
	number.Value = value
	return number, nil
}

func (p *parser) span() (Span, *SyntaxError) {
	text := p.next()
	if name, stated, _ := strings.Cut(text, "::"); strings.HasPrefix(text, "$") {
		if stated != "" && stated != "minutes" || strings.HasSuffix(text, "::") {
			return Span{}, p.fail(1, "a length of time is in minutes, not %q", stated)
		}
		return Span{Var: name[1:]}, nil
	}
	if text == "" {
		return Span{}, p.fail(1, "a length of time is expected, as 20m")
	}
	unit, ok := map[byte]time.Duration{'m': time.Minute, 'h': time.Hour, 'd': 24 * time.Hour}[text[len(text)-1]]
	count, err := strconv.ParseFloat(text[:len(text)-1], 64)
	if !ok || err != nil || count <= 0 {
		return Span{}, p.fail(1, "a length of time is expected, as 20m, not %q", text)
	}
	return Span{Length: time.Duration(count * float64(unit))}, nil
}
