package buckets

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// maxRule is the longest string that is read as a rule, and maxDepth how deep its brackets go
const (
	maxRule  = 1000
	maxDepth = 20
)

// tokens are the parts of a rule's string: a length of time as 20m, a number, a variable as $low, a name, an
// operator, a bracket or a comma
var tokens = regexp.MustCompile(`\s*(\d+(?:\.\d+)?[mhd]\b|\d+(?:\.\d+)?|\$[a-z_][a-z0-9_]*|[a-z_][a-z0-9_.]*|<=|>=|!=|[<>=(),-])`)

// functions are the functions of Agg, and words the words of a rule, which no signal is named
var (
	functions = []string{"last", "sum", "count", "min", "max", "avg", "delta", "ahead"}
	words     = []string{"and", "or", "not", "no", "then", "within", "for", "in", "last", "next"}
	operators = []string{"<", "<=", ">", ">=", "=", "!="}
)

type parser struct {
	parts []string
	at    int
	depth int
}

// Parse reads a rule from its string:
//
//	rule   = part { "or" part }
//	part   = step { "and" step }
//	step   = term { "then" term "within" span }          "a then b within 20m" is "a and b in next 20m"
//	term   = "not" term | ["no"] ask [window]
//	ask    = "(" rule ")" | function "(" signal ["," span] ")" op number | signal [op number]
//	window = "within" span | "in" "last" span | "in" "next" span | "for" span
//	span   = 20m, 2h, 1d or $variable (minutes)
//	number = 70, 5.5, $variable, each with "-" before it or not
//
// See Is, Agg and Window for what each asks.
func Parse(text string) (Query, error) {
	if len(text) > maxRule {
		return nil, fmt.Errorf("a rule is at most %d characters", maxRule)
	}
	p, rest := &parser{}, strings.ToLower(text)
	for strings.TrimSpace(rest) != "" {
		found := tokens.FindStringSubmatchIndex(rest)
		if found == nil || found[0] != 0 {
			return nil, fmt.Errorf("cannot read %q", strings.TrimSpace(rest))
		}
		p.parts, rest = append(p.parts, rest[found[2]:found[3]]), rest[found[1]:]
	}
	query, err := p.rule()
	if err == nil && p.at < len(p.parts) {
		err = fmt.Errorf("%q is not expected", p.peek())
	}
	if err != nil {
		return nil, err
	}
	return query, nil
}

func (p *parser) peek() string {
	if p.at < len(p.parts) {
		return p.parts[p.at]
	}
	return ""
}

// take moves past the next part if it is the word, and says whether it was
func (p *parser) take(word string) bool {
	if p.peek() == word {
		p.at++
		return true
	}
	return false
}

func (p *parser) expect(word string) error {
	if !p.take(word) {
		return fmt.Errorf("%q is expected, not %q", word, p.peek())
	}
	return nil
}

// list reads rules with a word between them, one rule alone as itself
func (p *parser) list(word string, each func() (Query, error), all func([]Query) Query) (Query, error) {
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

func (p *parser) rule() (Query, error) {
	return p.list("or", p.part, func(rules []Query) Query { return Or(rules) })
}

func (p *parser) part() (Query, error) {
	return p.list("and", p.step, func(rules []Query) Query { return And(rules) })
}

func (p *parser) step() (Query, error) {
	query, err := p.term(true)
	for err == nil && p.take("then") {
		var next Query
		var span Span
		if next, err = p.term(false); err != nil {
			break
		}
		if err = p.expect("within"); err != nil {
			break
		}
		span, err = p.span()
		query = And{query, Window{Of: next, Quant: Any, Dir: Next, Span: span}}
	}
	return query, err
}

// term reads an ask, with "no" or "not" before it and a window after it. After "then" the window is not read: its
// "within" is the "then"'s.
func (p *parser) term(window bool) (Query, error) {
	if p.take("not") {
		of, err := p.term(window)
		return Not{Of: of}, err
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
				return nil, fmt.Errorf(`"last" or "next" is expected after "in", not %q`, p.peek())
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
	return Window{Of: query, Quant: quant, Dir: dir, Span: span}, err
}

func (p *parser) ask() (Query, error) {
	if p.take("(") {
		if p.depth++; p.depth > maxDepth {
			return nil, fmt.Errorf("a rule's brackets are at most %d deep", maxDepth)
		}
		query, err := p.rule()
		if err != nil {
			return nil, err
		}
		p.depth--
		return query, p.expect(")")
	}
	name := p.peek()
	p.at++
	if slices.Contains(functions, name) && p.take("(") {
		agg := Agg{Func: name, Signal: p.peek()}
		p.at++
		if !signal(agg.Signal) {
			return nil, fmt.Errorf("%q is not a signal", agg.Signal)
		}
		var err error
		if p.take(",") {
			if agg.Span, err = p.span(); err != nil {
				return nil, err
			}
		}
		if err = p.expect(")"); err != nil {
			return nil, err
		}
		if agg.Op = p.peek(); !slices.Contains(operators, agg.Op) {
			return nil, fmt.Errorf("an operator is expected after %s(...), not %q", name, agg.Op)
		}
		p.at++
		agg.Value, err = p.number()
		return agg, err
	}
	if !signal(name) {
		return nil, fmt.Errorf("%q is not a signal", name)
	}
	is := Is{Signal: name}
	if slices.Contains(operators, p.peek()) {
		is.Op = p.peek()
		p.at++
		var err error
		if is.Value, err = p.number(); err != nil {
			return nil, err
		}
	}
	return is, nil
}

// signal is whether a part of a rule can name a signal: a name that is not one of a rule's words
func signal(name string) bool {
	return name != "" && (name[0] == '_' || name[0] >= 'a' && name[0] <= 'z') && !slices.Contains(words, name)
}

func (p *parser) number() (Number, error) {
	number := Number{Negative: p.take("-")}
	text := p.peek()
	p.at++
	if strings.HasPrefix(text, "$") {
		number.Var = text[1:]
		return number, nil
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return number, fmt.Errorf("a number is expected, not %q", text)
	}
	number.Value = value
	return number, nil
}

func (p *parser) span() (Span, error) {
	text := p.peek()
	p.at++
	if strings.HasPrefix(text, "$") {
		return Span{Var: text[1:]}, nil
	}
	if text == "" {
		return Span{}, fmt.Errorf("a length of time is expected, as 20m")
	}
	unit, ok := map[byte]time.Duration{'m': time.Minute, 'h': time.Hour, 'd': 24 * time.Hour}[text[len(text)-1]]
	count, err := strconv.ParseFloat(text[:len(text)-1], 64)
	if !ok || err != nil || count <= 0 {
		return Span{}, fmt.Errorf("a length of time is expected, as 20m, not %q", text)
	}
	return Span{Length: time.Duration(count * float64(unit))}, nil
}
