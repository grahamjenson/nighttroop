// Package workflow runs state machines, as Temporal and Step Functions run workflows, for one thing each: a person's
// alarm, a site's connector, an email to verify. A workflow's states, and the ways out of each, are written in YAML,
// and what a task state does is a Go function. A step is pure: from a state, its context and an input (an event, or
// only the time), it gives the next state, the effects to send, and a record of each move and why. The same inputs
// always give the same step, so a step can be replayed, and a person can be told why each move was made.
package workflow

import (
	"bytes"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Definition is a workflow as its YAML writes it: the state it starts in, the events it waits for, and its states
type Definition struct {
	Name        string               `yaml:"name"`
	Version     int                  `yaml:"version"` // a change to what a step does is a new version, so old records replay
	Description string               `yaml:"description"`
	Start       string               `yaml:"start"`
	Events      map[string]*EventDef `yaml:"events"` // each event a wait state can be moved by
	// Timers are each until timer a wait state has, and the words of its line in a diagram as its time comes
	Timers  map[string]string     `yaml:"timers"`
	Effects map[string]*EffectDef `yaml:"effects"`
	States  map[string]*State     `yaml:"states"`
}

// EventDef is an event as the YAML declares it: the words of its line in a diagram, as "The archive failed", and what
// it is, with its payload
type EventDef struct {
	Label       string `yaml:"label"`
	Description string `yaml:"description"`
}

// EffectDef is an effect as the YAML declares it: what it does, how many times it is tried, and the events that tell
// the workflow how it went. A step only records an effect; the runner (data/db) sends it after the step is kept.
type EffectDef struct {
	Description string `yaml:"description"`
	// Tries is how many times it is tried before it fails, 0 for DefaultTries
	Tries int `yaml:"tries"`
	// Sent is the event the workflow is given when it is sent, with what the sender gave as its payload
	Sent string `yaml:"sent"`
	// Failed is the event the workflow is given when its last try fails, with {"error": why} as its payload
	Failed string `yaml:"failed"`
}

// DefaultTries is how many times an effect is tried when its YAML does not say, and MaxTries the most it can say
const (
	DefaultTries = 5
	MaxTries     = 20
)

// TriesOf is how many times an effect is tried
func (e *EffectDef) TriesOf() int {
	if e.Tries == 0 {
		return DefaultTries
	}
	return e.Tries
}

// State is one state of a workflow. A task state runs its Go task and moves on by the outcome it gives. A wait state
// waits for an event in On, or for its time: After a duration, or Until the time a Go timer gives, then moves to
// Then. An end state moves no more.
type State struct {
	Description string `yaml:"description"`
	// Question is what a task with more than one outcome asks, and each outcome is an answer to it. A task with one
	// outcome is an action, and asks nothing.
	Question string            `yaml:"question"`
	Task     string            `yaml:"task"`
	Effects  []string          `yaml:"effects"` // the effects its task can send
	Next     map[string]string `yaml:"next"`    // the state each outcome of its task moves to
	On       map[string]string `yaml:"on"`
	After    string            `yaml:"after"`
	Until    string            `yaml:"until"`
	Then     string            `yaml:"then"`
	// EventFirst is that an event that moves the state to then moves it alone, though the wait's time passed before
	// the event: the event's state does what the time's would, with newer input, as a check at an alarm's repeat
	EventFirst bool `yaml:"event_first"`
	End        bool `yaml:"end"`
}

// name is what a state, event, outcome, task, timer or effect is named, so each can be a key, and a word in a diagram
var name = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// Parse reads a workflow from its YAML, and is an error if a field is not known or the workflow cannot run: a name
// that is not snake case, a move to a state there is not, an event not declared, a state no move reaches, or a state
// that is a task and also waits
func Parse(yml []byte) (*Definition, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(yml))
	decoder.KnownFields(true)
	var d Definition
	if err := decoder.Decode(&d); err != nil {
		return nil, fmt.Errorf("workflow: %w", err)
	}
	if err := d.check(); err != nil {
		return nil, fmt.Errorf("workflow %s: %w", d.Name, err)
	}
	return &d, nil
}

func (d *Definition) check() error {
	if !name.MatchString(d.Name) || d.Version < 1 {
		return fmt.Errorf("needs a snake case name and a version of 1 or more")
	}
	if d.States[d.Start] == nil {
		return fmt.Errorf("starts in %q, which is not a state", d.Start)
	}
	for _, event := range slices.Sorted(maps.Keys(d.Events)) {
		if !name.MatchString(event) {
			return fmt.Errorf("event %q is not snake case", event)
		} else if e := d.Events[event]; e == nil || !labelled(e.Label) {
			return fmt.Errorf("event %s: %s", event, needsLabel)
		}
	}
	for _, timer := range slices.Sorted(maps.Keys(d.Timers)) {
		switch {
		case !name.MatchString(timer):
			return fmt.Errorf("timer %q is not snake case", timer)
		case !labelled(d.Timers[timer]):
			return fmt.Errorf("timer %s: %s", timer, needsLabel)
		case !slices.ContainsFunc(slices.Collect(maps.Values(d.States)), func(s *State) bool { return s != nil && s.Until == timer }):
			return fmt.Errorf("timer %s: no state waits until it", timer)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(d.Effects)) {
		if err := d.checkEffect(id, d.Effects[id]); err != nil {
			return fmt.Errorf("effect %s: %w", id, err)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(d.States)) {
		if err := d.checkState(id, d.States[id]); err != nil {
			return fmt.Errorf("state %s: %w", id, err)
		}
	}
	if order := d.Order(); len(order) < len(d.States) {
		for _, id := range slices.Sorted(maps.Keys(d.States)) {
			if !slices.Contains(order, id) {
				return fmt.Errorf("state %s: no move reaches it", id)
			}
		}
	}
	return nil
}

func (d *Definition) checkState(id string, s *State) error {
	if s == nil || !name.MatchString(id) {
		return fmt.Errorf("is not snake case, or is empty")
	}
	waits := len(s.On) > 0 || s.After != "" || s.Until != "" || s.Then != ""
	switch {
	case s.End && (waits || s.Task != "" || len(s.Next) > 0 || len(s.Effects) > 0):
		return fmt.Errorf("ends, so has no task and does not wait")
	case s.Task != "" && (waits || !name.MatchString(s.Task) || len(s.Next) == 0):
		return fmt.Errorf("runs a task, so needs a snake case task and a next state of each outcome, and does not wait")
	case s.Task == "" && (len(s.Next) > 0 || len(s.Effects) > 0 || s.Question != ""):
		return fmt.Errorf("has no task, so has no next, effects or question")
	case strings.ContainsAny(s.Question, "\"<>|"):
		return fmt.Errorf("question has \", <, > or |, which a diagram cannot show")
	case len(s.Next) > 1 && !strings.HasSuffix(s.Question, "?"):
		return fmt.Errorf("has more than one outcome, so needs a question that ends with ?, which each outcome answers")
	case len(s.Next) == 1 && s.Question != "":
		return fmt.Errorf("has one outcome, so is an action, and asks no question")
	case s.After != "" && s.Until != "":
		return fmt.Errorf("waits after a duration or until a timer, not both")
	case (s.After != "" || s.Until != "") != (s.Then != ""):
		return fmt.Errorf("needs then with after or until, and after or until with then")
	case s.Task == "" && !s.End && !waits:
		return fmt.Errorf("has no way out: add a task, on, after or until, or end")
	case s.EventFirst && (s.Then == "" || !slices.Contains(slices.Collect(maps.Values(s.On)), s.Then)):
		return fmt.Errorf("has event_first, so needs then, and an event in on that moves to then")
	case s.Until != "" && !name.MatchString(s.Until):
		return fmt.Errorf("until timer %q is not snake case", s.Until)
	}
	if s.After != "" {
		if wait, err := time.ParseDuration(s.After); err != nil || wait <= 0 {
			return fmt.Errorf("after %q is not a duration over 0, as 5m", s.After)
		}
	}
	for _, effect := range s.Effects {
		if d.Effects[effect] == nil {
			return fmt.Errorf("sends %q, which is not one of its effects", effect)
		}
	}
	for _, event := range slices.Sorted(maps.Keys(s.On)) {
		if _, ok := d.Events[event]; !ok {
			return fmt.Errorf("waits on %q, which is not one of its events", event)
		}
	}
	if _, ok := d.Timers[s.Until]; s.Until != "" && !ok {
		return fmt.Errorf("waits until %q, which is not one of its timers", s.Until)
	}
	for _, way := range d.ways(s) {
		if !name.MatchString(way.by) {
			return fmt.Errorf("outcome %q is not snake case", way.by)
		} else if d.States[way.to] == nil {
			return fmt.Errorf("moves by %s to %q, which is not a state", way.by, way.to)
		}
	}
	return nil
}

// checkEffect is an error if an effect's name is not snake case, it is tried less than one time or more than
// MaxTries, it names an event there is not, or no state sends it
func (d *Definition) checkEffect(id string, e *EffectDef) error {
	switch {
	case e == nil || !name.MatchString(id):
		return fmt.Errorf("is not snake case, or is empty")
	case e.Tries < 0 || e.Tries > MaxTries:
		return fmt.Errorf("is tried %d times, not 1 to %d", e.Tries, MaxTries)
	case !slices.ContainsFunc(slices.Collect(maps.Values(d.States)), func(s *State) bool { return s != nil && slices.Contains(s.Effects, id) }):
		return fmt.Errorf("no state sends it")
	}
	for _, event := range []string{e.Sent, e.Failed} {
		if _, ok := d.Events[event]; event != "" && !ok {
			return fmt.Errorf("gives the event %q, which is not one of its events", event)
		}
	}
	return nil
}

// way is a move out of a state: by an outcome of its task, an event, or its time, to a state
type way struct{ by, label, to string }

// ways are the moves out of a state, by outcome then by event, in the order of their names, then by its time
func (d *Definition) ways(s *State) []way {
	var ways []way
	for _, outcome := range slices.Sorted(maps.Keys(s.Next)) {
		ways = append(ways, way{outcome, outcome, s.Next[outcome]})
	}
	for _, event := range slices.Sorted(maps.Keys(s.On)) {
		var label string
		if e := d.Events[event]; e != nil {
			label = e.Label
		}
		ways = append(ways, way{event, label, s.On[event]})
	}
	if s.After != "" {
		ways = append(ways, way{"after", "After " + inWords(s.After), s.Then})
	} else if s.Until != "" {
		ways = append(ways, way{"until", d.Timers[s.Until], s.Then})
	}
	return ways
}

// needsLabel is the error of an event or a timer with no label, or with one that a diagram cannot show
const needsLabel = "needs a label, the words of its line in a diagram, with no \", <, >, |, * or `"

// labelled is whether a label is one a diagram can show
func labelled(label string) bool {
	return strings.TrimSpace(label) != "" && !strings.ContainsAny(label, "\"<>|*`")
}

// inWords is a duration as a person says it, as "1 hour 30 minutes" for 90m
func inWords(after string) string {
	wait, err := time.ParseDuration(after)
	if err != nil {
		return after
	}
	var words []string
	for _, unit := range []struct {
		d    time.Duration
		name string
	}{{time.Hour, "hour"}, {time.Minute, "minute"}, {time.Second, "second"}} {
		if n := wait / unit.d; n > 0 {
			word := fmt.Sprintf("%d %s", n, unit.name)
			if n > 1 {
				word += "s"
			}
			words, wait = append(words, word), wait-n*unit.d
		}
	}
	if len(words) == 0 || wait > 0 {
		return after
	}
	return strings.Join(words, " ")
}

// Order is the states a move reaches from the start, nearest first, so a diagram reads from the start
func (d *Definition) Order() []string {
	order := []string{d.Start}
	for i := 0; i < len(order); i++ {
		for _, way := range d.ways(d.States[order[i]]) {
			if d.States[way.to] != nil && !slices.Contains(order, way.to) {
				order = append(order, way.to)
			}
		}
	}
	return order
}
