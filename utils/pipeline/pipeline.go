// Package pipeline is the steps that a request goes through before its handler, written in one YAML file
// (pipeline.yml). Each router builds its chain of middleware from a list of the file. docs/pipeline.md draws it.
package pipeline

//go:generate go run ./gen/docs

import (
	_ "embed"
	"fmt"
	"maps"
	"net/http"
	"slices"

	"gopkg.in/yaml.v3"
)

//go:embed pipeline.yml
var yml []byte

// Step is one step of a request: a middleware. A nil Step is a step that is off, as Sentry's with no SENTRY_DSN.
type Step = func(http.Handler) http.Handler

// Steps are the steps that a router gives for a list, by their names in pipeline.yml
type Steps map[string]Step

// About is what pipeline.yml says of a step
type About struct {
	Does    string
	Refuses string
}

// List is one list of pipeline.yml
type List struct {
	Name  string `yaml:"-"`
	Says  string
	Steps []string
	Some  []string
	Then  []string
}

// File is pipeline.yml: each step, and each list in the order of the file
type File struct {
	Steps map[string]About
	Lists []List
	lists map[string]List
}

// All is pipeline.yml. A mistake in the file stops the start of the server, and each test of a router.
var All = mustLoad(yml)

func mustLoad(raw []byte) *File {
	var in struct {
		Steps map[string]About
		Lists yaml.Node
	}
	if err := yaml.Unmarshal(raw, &in); err != nil {
		panic(fmt.Sprintf("pipeline.yml: %v", err))
	}
	f := &File{Steps: in.Steps, lists: map[string]List{}}
	for i := 0; i+1 < len(in.Lists.Content); i += 2 {
		list := List{Name: in.Lists.Content[i].Value}
		if err := in.Lists.Content[i+1].Decode(&list); err != nil {
			panic(fmt.Sprintf("pipeline.yml: list %s: %v", list.Name, err))
		}
		f.Lists, f.lists[list.Name] = append(f.Lists, list), list
	}
	for _, list := range f.Lists {
		for _, name := range slices.Concat(list.Steps, list.Some, list.Then) {
			_, isStep := f.Steps[name]
			if _, isList := f.lists[name]; !isStep && !isList || isList && slices.Contains(list.Some, name) {
				panic(fmt.Sprintf("pipeline.yml: list %s has %q, which is not a step (or, in `steps` and `then`, a list)", list.Name, name))
			}
		}
	}
	return f
}

// Expand is the steps of the list in order, with the steps of each list that it names in their place
func (f *File) Expand(list string) (names []string) {
	l, ok := f.lists[list]
	if !ok {
		panic(fmt.Sprintf("pipeline: pipeline.yml has no list %q", list))
	}
	for _, name := range l.Steps {
		if _, isList := f.lists[name]; isList {
			names = append(names, f.Expand(name)...)
		} else {
			names = append(names, name)
		}
	}
	return names
}

// Of is the steps of the list in the order of pipeline.yml, without those that are off, for a router to use. The
// steps given must be those of the list, no more and no fewer, and then must be the lists that the code sends a
// request to after it, which are the `then` of the list: if not it panics, so the code and the file cannot differ.
func Of(list string, steps Steps, then ...string) []Step {
	names := All.Expand(list)
	if given := slices.Sorted(maps.Keys(steps)); !slices.Equal(given, slices.Sorted(slices.Values(names))) {
		panic(fmt.Sprintf("pipeline: the list %s is %v in pipeline.yml, and the code gives %v", list, names, given))
	}
	if want := All.lists[list].Then; !slices.Equal(slices.Sorted(slices.Values(then)), slices.Sorted(slices.Values(want))) {
		panic(fmt.Sprintf("pipeline: after the list %s is %v in pipeline.yml, and %v in the code", list, want, then))
	}
	chain := make([]Step, 0, len(names))
	for _, name := range names {
		if steps[name] != nil {
			chain = append(chain, steps[name])
		}
	}
	return chain
}

// Handler is the handler behind the steps of the list: the first step of the list gets the request first. The handler
// sends the request to one of the lists of then.
func Handler(list string, steps Steps, handler http.Handler, then ...string) http.Handler {
	for _, step := range slices.Backward(Of(list, steps, then...)) {
		handler = step(handler)
	}
	return handler
}

// Journey is one way of a request through the lists, from the first list to one where a handler answers it
type Journey struct {
	// Lists are the lists of the journey, in order
	Lists []string
	// Steps are the steps of each list, in order, and Some the steps that only some routes of the journey have
	Steps, Some []string
}

// Journeys is each way of a request from the first list to a list with no `then`, or with steps of its own routes
// (`some`), in the order of the file
func (f *File) Journeys() (journeys []Journey) {
	var walk func(Journey, string)
	walk = func(to Journey, name string) {
		list := f.lists[name]
		to = Journey{append(slices.Clone(to.Lists), name), append(slices.Clone(to.Steps), f.Expand(name)...), to.Some}
		if len(list.Then) == 0 || len(list.Some) > 0 {
			journeys = append(journeys, Journey{to.Lists, to.Steps, list.Some})
		}
		for _, next := range list.Then {
			walk(to, next)
		}
	}
	walk(Journey{}, f.Lists[0].Name)
	return journeys
}

// Some is the step, for the routes of the list that have it. It panics if the step is not in the `some` of the list.
func Some(list, name string, step Step) Step {
	if !slices.Contains(All.lists[list].Some, name) {
		panic(fmt.Sprintf("pipeline: %q is not in the `some` of the list %s in pipeline.yml", name, list))
	}
	return step
}
