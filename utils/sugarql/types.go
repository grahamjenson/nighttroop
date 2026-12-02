package sugarql

import (
	"fmt"
	"math"
	"strconv"
	"time"
)

// Type is what a variable, or a number of a rule, is a value of: its name, the unit the engine has it in, and the
// values it can have. Every variable of a rule has a type: the type of what it is compared with, as $low in
// "glucose < $low" is a glucose, or the type the rule states after it, as "$low::glucose". A value outside its type
// is refused when a rule a person wrote is checked and when a rule is asked, so a low cannot be negative.
//
// The engine has every value in its type's Unit: a glucose is always mg/dL. A person who uses mmol/L is shown, and
// types, a glucose in mmol/L; converting it is its caller's, which the type tells which values to convert.
type Type struct {
	Name, Unit string
	Min, Max   float64
	// Whole is a type with no part values, as minutes, and Signed one a rule can write a "-" before
	Whole, Signed bool
}

// Types are the types, by name
var Types = map[string]Type{
	"glucose":        {Name: "glucose", Unit: "mg/dL", Min: 20, Max: 1000},
	"glucose_change": {Name: "glucose_change", Unit: "mg/dL", Min: 0, Max: 500, Signed: true},
	"minutes":        {Name: "minutes", Unit: "min", Min: 0, Max: float64(MaxRange / time.Minute), Whole: true},
	"units":          {Name: "units", Unit: "U", Min: 0, Max: 500},
	"rate":           {Name: "rate", Unit: "U/hr", Min: 0, Max: 50},
	"grams":          {Name: "grams", Unit: "g", Min: 0, Max: 1000},
	"percent":        {Name: "percent", Unit: "%", Min: 0, Max: 100},
	"hour":           {Name: "hour", Unit: "h", Min: 0, Max: 23, Whole: true},
	"count":          {Name: "count", Min: 0, Max: float64(MaxRange / time.Minute), Whole: true},
	"number":         {Name: "number", Min: -1e9, Max: 1e9, Signed: true},
}

// wrong is why a value is not one of the type, or "" when it is one
// Text is the type of a variable that is the value of a label, as a device's name
var Text = Type{Name: "text"}

// wrongValue is why a variable's value is not one of the type, or "" when it is: text for a label, and a number of
// the type for any other
func (t Type) wrongValue(value any) string {
	text, isText := value.(string)
	number, isNumber := Vars{"": value}.number("")
	switch {
	case t.Name == Text.Name && !isText:
		return fmt.Sprintf("%v is not text, as the value of a label is", value)
	case t.Name == Text.Name:
		return ""
	case !isNumber:
		return fmt.Sprintf("%q is not a number, as %s is", text, t.Name)
	}
	return t.wrong(number)
}

func (t Type) wrong(value float64) string {
	text := strconv.FormatFloat(value, 'f', -1, 64)
	switch {
	case math.IsNaN(value) || value < t.Min || value > t.Max:
		return fmt.Sprintf("%s is outside %s: %s to %s%s", text, t.Name,
			strconv.FormatFloat(t.Min, 'f', -1, 64), strconv.FormatFloat(t.Max, 'f', -1, 64), t.unit())
	case t.Whole && value != math.Trunc(value):
		return fmt.Sprintf("%s is not a whole number, as %s is", text, t.Name)
	}
	return ""
}

func (t Type) unit() string {
	if t.Unit == "" {
		return ""
	}
	return " " + t.Unit
}

// Def is what a schema says of a metric: whether it is a state or an event; the type of its values, "number" when it
// does not say; and for a state, how long a value is still the metric's after it was set, Hold when it does not
// say: a glucose reading for 15 minutes, a basal rate until the next one.
//
// A state can be Of an event: glucose is of glucose_reading. Such a state is not set: its value is the newest of
// the event's, for its hold, so a loader adds the readings only and a rule can ask of either.
type Def struct {
	Kind Kind
	Type string
	Hold time.Duration
	Of   string
}

// typed is a number of a rule with the type it is compared as, and whether it is a length of time
type typed struct {
	number Number
	typ    string
	// stated is the type the rule states after a variable, "" when it states none
	stated string
}

// numbers are every number and length of time of a rule, each with the type it is compared as by the schema: a
// metric's type, a count for count_over_time, a change for a delta of glucose, and minutes for a length of time
func numbers(q Query, schema Schema) []typed {
	of := func(metric string) string {
		if metric == Hour {
			return "hour"
		}
		if def, ok := schema[metric]; ok && def.Type != "" {
			return def.Type
		}
		return "number"
	}
	var all []typed
	span := func(s Span) {
		if s != (Span{}) {
			all = append(all, typed{number: Number{Value: float64(s.Length / time.Minute), Var: s.Var}, typ: "minutes"})
		}
	}
	visit(q, func(q Query) {
		switch q := q.(type) {
		case Is:
			if q.Op != "" {
				all = append(all, typed{number: q.Value, typ: of(q.Metric), stated: q.Value.Type})
			}
		case Agg:
			typ := of(q.Metric)
			switch {
			case q.Func == "count_over_time":
				typ = "count"
			case q.Func == "delta" && typ == "glucose":
				typ = "glucose_change"
			case q.Func == "delta":
				typ = "number"
			}
			all = append(all, typed{number: q.Value, typ: typ, stated: q.Value.Type})
			span(q.Range)
			span(q.Offset)
			span(q.Ahead)
		case Window:
			span(q.Span)
		case Seq:
			for _, step := range q.Then {
				span(step.Within)
			}
		}
	})
	return all
}

// VariableTypes is the type of each variable a rule names, by the schema: the type a rule states, or else the type
// of what the variable is compared with. It is what a form shows each variable as, in the unit a person uses. A
// variable a rule compares as two types, or states a type the engine has not got, has the first of them here, and
// is an issue of Validate.
func VariableTypes(q Query, schema Schema) map[string]Type {
	types := map[string]Type{}
	for _, n := range numbers(q, schema) {
		if _, has := types[n.number.Var]; n.number.Var == "" || has {
			continue
		}
		typ, ok := Types[n.stated]
		if !ok {
			typ = Types[n.typ]
		}
		types[n.number.Var] = typ
	}
	visit(q, func(q Query) {
		variables := map[string]string{}
		switch q := q.(type) {
		case Is:
			variables = q.LabelVars
		case Agg:
			variables = q.LabelVars
		}
		for _, name := range variables {
			types[name] = Text
		}
	})
	return types
}
