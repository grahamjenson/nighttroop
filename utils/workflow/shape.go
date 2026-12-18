package workflow

import (
	"encoding"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
)

// Shape is what the open workflows of a version keep in the workflow DB, which the machine of the version must still
// read: the state each is in, the events that wait for a state, the time its wait ends, the effects not sent, and the
// context. A change to a version that removes one strands the workflows that have it, so it is a new version (README,
// Versions).
type Shape struct {
	States []string `json:"states"`
	// Waits are each event a state waits for, as "state event": an event kept for a workflow in the state
	Waits []string `json:"waits"`
	// Timed are the states that wait for a time (after or until): a workflow in one keeps the time its wait ends
	Timed   []string `json:"timed"`
	Effects []string `json:"effects"`
	// Context is the JSON type of each field of the context, by its path, as "machines[].state"
	Context map[string]string `json:"context"`
}

// Shape is the shape of the machine's workflows
func (m *Machine[C]) Shape() Shape {
	d := m.Definition
	s := Shape{States: slices.Sorted(maps.Keys(d.States)), Effects: slices.Sorted(maps.Keys(d.Effects)), Waits: []string{},
		Timed: []string{}, Context: map[string]string{}}
	for name, state := range d.States {
		if state.Then != "" {
			s.Timed = append(s.Timed, name)
		}
		for event := range state.On {
			s.Waits = append(s.Waits, name+" "+event)
		}
	}
	slices.Sort(s.Waits)
	slices.Sort(s.Timed)
	contextShape(reflect.TypeFor[C](), "", s.Context, map[reflect.Type]bool{})
	return s
}

// Missing is what s has that now does not, or has as another JSON type: what a workflow of s keeps that the machine
// of now cannot read. A context field that now adds is not missing, as an old workflow has it empty.
func (s Shape) Missing(now Shape) []string {
	var missing []string
	for kind, names := range map[string][2][]string{"state": {s.States, now.States}, "wait": {s.Waits, now.Waits},
		"timed wait": {s.Timed, now.Timed}, "effect": {s.Effects, now.Effects}} {
		for _, name := range names[0] {
			if !slices.Contains(names[1], name) {
				missing = append(missing, fmt.Sprintf("%s %q is removed", kind, name))
			}
		}
	}
	for path, was := range s.Context {
		if is, ok := now.Context[path]; !ok {
			missing = append(missing, fmt.Sprintf("context field %q is removed", path))
		} else if is != was {
			missing = append(missing, fmt.Sprintf("context field %q is %s, not %s", path, is, was))
		}
	}
	slices.Sort(missing)
	return missing
}

// Union is s with what now adds, so a thing added to a version and then removed from it is missing too
func (s Shape) Union(now Shape) Shape {
	u := Shape{Context: maps.Clone(s.Context)}
	u.States = union(s.States, now.States)
	u.Waits = union(s.Waits, now.Waits)
	u.Timed = union(s.Timed, now.Timed)
	u.Effects = union(s.Effects, now.Effects)
	maps.Copy(u.Context, now.Context)
	return u
}

// union is each name of a and of b, sorted, and an empty list, not none, if there is no name, as JSON writes it
func union(a, b []string) []string {
	u := append(append([]string{}, a...), b...)
	slices.Sort(u)
	return slices.Compact(u)
}

var (
	jsonMarshaler = reflect.TypeFor[json.Marshaler]()
	textMarshaler = reflect.TypeFor[encoding.TextMarshaler]()
)

// contextShape adds the JSON type of t at path, and of each field in it, as encoding/json writes it. A type that
// writes its own JSON is "json", as its fields are not known.
func contextShape(t reflect.Type, path string, shape map[string]string, seen map[reflect.Type]bool) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	at := func(kind string) {
		if path != "" {
			shape[path] = kind
		}
	}
	switch {
	case t.Implements(jsonMarshaler) || reflect.PointerTo(t).Implements(jsonMarshaler):
		at("json")
		return
	case t.Implements(textMarshaler) || reflect.PointerTo(t).Implements(textMarshaler):
		at("string")
		return
	}
	switch t.Kind() {
	case reflect.String:
		at("string")
	case reflect.Bool:
		at("bool")
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8,
		reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Float32, reflect.Float64:
		at("number")
	case reflect.Interface:
		at("any")
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 {
			at("string") // base64
			return
		}
		at("array")
		contextShape(t.Elem(), path+"[]", shape, seen)
	case reflect.Map:
		at("map")
		contextShape(t.Elem(), path+"{}", shape, seen)
	case reflect.Struct:
		at("object")
		if seen[t] {
			return
		}
		seen[t] = true
		defer delete(seen, t)
		fields(t, path, shape, seen)
	default:
		at(t.Kind().String())
	}
}

// fields adds the shape of each field of struct t that encoding/json writes, with an embedded struct's fields as its
// own
func fields(t reflect.Type, path string, shape map[string]string, seen map[reflect.Type]bool) {
	for i := range t.NumField() {
		f := t.Field(i)
		tag, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if tag == "-" || (!f.IsExported() && !f.Anonymous) {
			continue
		}
		ft := f.Type
		for ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		if f.Anonymous && tag == "" && ft.Kind() == reflect.Struct {
			fields(ft, path, shape, seen)
			continue
		}
		name := tag
		if name == "" {
			name = f.Name
		}
		if path != "" {
			name = path + "." + name
		}
		contextShape(f.Type, name, shape, seen)
	}
}
