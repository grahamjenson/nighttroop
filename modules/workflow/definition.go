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

	"github.com/robfig/cron/v3"
	"gopkg.in/yaml.v3"
)

// Definition is a workflow as its YAML writes it: the state it starts in, the events it waits for, and its states
type Definition struct {
	Name        string `yaml:"name"`
	Version     int    `yaml:"version"` // a change that strands what an open workflow keeps is a new version (README, Versions)
	Description string `yaml:"description"`
	Start       string `yaml:"start"`
	// Machine is the name of the state machine (modules/statemachine) whose moves the workflow's move states make, as
	// the site's states. Its Go gives the machine (Funcs.Machine).
	Machine string `yaml:"machine"`
	// Keep is how long a workflow of the kind is kept after it ends, in whole hours, as "72h". The module deletes
	// nothing: the program that keeps the workflows reads KeepFor. A definition that does not say has none.
	Keep string `yaml:"keep"`
	// Triggers are what starts a workflow of the kind with no call from Go, as a schedule: each one starts a new
	// workflow, which runs to its end
	Triggers *Triggers            `yaml:"triggers"`
	Events   map[string]*EventDef `yaml:"events"` // each event a wait state can be moved by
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

// Triggers are the triggers of a workflow, each under its own key
type Triggers struct {
	// Schedule starts a workflow at each time of a cron schedule, as a cron job runs
	Schedule *ScheduleDef `yaml:"schedule"`
	// Events are the events that start a workflow of a thing that has none open: the new workflow then reads the
	// event. An event that is not one of them is only for a workflow that is open.
	Events []string `yaml:"events"`
	// When are the event triggers that start a workflow only when their Go function says so of the event's payload
	// (Funcs.StartWhen), each with the words of its line in a diagram, as "A check finds an alarm whose rule is true"
	When map[string]string `yaml:"when"`
	// Request is that a request starts a workflow, with its context: a person asks for it, and the program
	// that keeps the workflows starts it, as a backfill
	Request *RequestDef `yaml:"request"`
}

// RequestDef is a request trigger as the YAML declares it: the words of its line in a diagram, as "The person asks
// for a backfill"
type RequestDef struct {
	Label string `yaml:"label"`
}

// StartedBy is whether an event starts a workflow of a thing that has none open
func (d *Definition) StartedBy(event string) bool {
	return d.Triggers != nil && slices.Contains(d.Triggers.Events, event)
}

// ScheduleDef is a schedule trigger as the YAML declares it: its cron of 5 fields (minute, hour, day of month, month,
// day of week), as "0 3 * * *", or a word as "@hourly", in UTC, and the words of its line in a diagram, as "Each day
// at 03:00 UTC"
type ScheduleDef struct {
	Cron  string `yaml:"cron"`
	Label string `yaml:"label"`

	times cron.Schedule // Cron, as Parse read it
}

// Next is the schedule's next time after at, each in milliseconds
func (s *ScheduleDef) Next(at int64) int64 {
	return s.times.Next(time.UnixMilli(at).UTC()).UnixMilli()
}

// checkTriggers is an error if the triggers have none, an event trigger is not one of the events or is there two
// times, a when is not of an event trigger or has no label, the request has no label, or the schedule has no label or a cron that does not read. A cron of its own timezone is refused, as the
// times are in UTC.
func (d *Definition) checkTriggers() error {
	if d.Triggers == nil {
		return nil
	}
	for i, event := range d.Triggers.Events {
		if d.Events[event] == nil {
			return fmt.Errorf("triggers: events: %q is not one of its events", event)
		} else if slices.Index(d.Triggers.Events, event) != i {
			return fmt.Errorf("triggers: events: %q is there two times", event)
		}
	}
	for _, event := range slices.Sorted(maps.Keys(d.Triggers.When)) {
		if !slices.Contains(d.Triggers.Events, event) {
			return fmt.Errorf("triggers: when: %q is not one of triggers: events:", event)
		} else if !labelled(d.Triggers.When[event]) {
			return fmt.Errorf("triggers: when: %s: %s", event, needsLabel)
		}
	}
	s, request := d.Triggers.Schedule, d.Triggers.Request
	switch {
	case s == nil && request == nil && len(d.Triggers.Events) == 0:
		return fmt.Errorf("triggers: needs a trigger, as schedule, events or request")
	case request != nil && !labelled(request.Label):
		return fmt.Errorf("triggers: request: %s", needsLabel)
	case s == nil:
		return nil
	case !labelled(s.Label):
		return fmt.Errorf("triggers: schedule: %s", needsLabel)
	case strings.Contains(s.Cron, "="):
		return fmt.Errorf("triggers: schedule: cron %q has a timezone, and its times are in UTC", s.Cron)
	}
	var err error
	if s.times, err = cron.ParseStandard(s.Cron); err != nil {
		return fmt.Errorf("triggers: schedule: cron %q is not 5 fields, as \"0 3 * * *\", or a word, as @hourly: %w", s.Cron, err)
	}
	return nil
}

// EffectDef is an effect as the YAML declares it: what it does, how many times it is tried, and the events that tell
// the workflow how it went. A step only records an effect; the program that keeps the
// workflows sends it after it keeps the step.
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
	Question string `yaml:"question"`
	Task     string `yaml:"task"`
	// Move is the move of the workflow's state machine that the task makes. The step asks the machine first: if the
	// move is not allowed from the thing's state, the outcome is "no", and the task is not run.
	Move    string            `yaml:"move"`
	Effects []string          `yaml:"effects"` // the effects its task can send
	Next    map[string]string `yaml:"next"`    // the state each outcome of its task moves to
	On      map[string]string `yaml:"on"`
	After   string            `yaml:"after"`
	Until   string            `yaml:"until"`
	Then    string            `yaml:"then"`
	End     bool              `yaml:"end"`
	// Continue is an end state after which a new workflow of the same thing goes on, with the context, by the newest
	// version of the workflow, as a workflow that waits for ever is renewed: Temporal's continue-as-new. The program that keeps the
	// workflows starts the new one
	Continue bool `yaml:"continue"`
	// Forget is a state that continues, after which the workflows of the thing that continued before are deleted, with
	// their records, as no page reads them
	Forget bool `yaml:"forget"`

	wait time.Duration // After, as Parse read it
}

// snakeCase is what a state, event, outcome, task, timer or effect is named, so each can be a key, and a word in a
// diagram
var snakeCase = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// reserved are the names of the moves a workflow makes itself, so no event or outcome has one
var reserved = []string{"start", "after", "until"}

// named is an error if the name of an event or outcome is not snake case, or is reserved
func named(kind, n string) error {
	if !snakeCase.MatchString(n) {
		return fmt.Errorf("%s %q is not snake case", kind, n)
	} else if slices.Contains(reserved, n) {
		return fmt.Errorf("%s %q has a name the workflow uses: start, after or until", kind, n)
	}
	return nil
}

// Parse reads a workflow from its YAML, and is an error if a field is not known or the workflow cannot run. The
// README lists what it refuses.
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

// KeepFor is how long a workflow of the kind is kept after it ends (keep), or 0 if the definition does not say
func (d *Definition) KeepFor() time.Duration {
	keep, _ := time.ParseDuration(d.Keep)
	return keep
}

// MaxNameLength is the most characters a workflow's name has: the ID of each of its workflows is its name, "_" and
// 8 random characters, and an ID has at most 36
const MaxNameLength = 27

func (d *Definition) check() error {
	if !snakeCase.MatchString(d.Name) {
		return fmt.Errorf("needs a snake case name")
	} else if len(d.Name) > MaxNameLength {
		return fmt.Errorf("needs a name of at most %d characters, as its IDs start with it", MaxNameLength)
	} else if d.Version < 1 {
		return fmt.Errorf("needs a version of 1 or more")
	} else if d.States[d.Start] == nil {
		return fmt.Errorf("starts in %q, which is not a state", d.Start)
	} else if keep, err := time.ParseDuration(d.Keep); d.Keep != "" && (err != nil || keep < time.Hour || keep%time.Hour != 0) {
		return fmt.Errorf("keep %q is not whole hours, as 72h", d.Keep)
	}
	for _, event := range slices.Sorted(maps.Keys(d.Events)) {
		if err := named("event", event); err != nil {
			return err
		} else if e := d.Events[event]; e == nil || !labelled(e.Label) {
			return fmt.Errorf("event %s: %s", event, needsLabel)
		}
	}
	for _, timer := range slices.Sorted(maps.Keys(d.Timers)) {
		switch {
		case !snakeCase.MatchString(timer):
			return fmt.Errorf("timer %q is not snake case", timer)
		case !labelled(d.Timers[timer]):
			return fmt.Errorf("timer %s: %s", timer, needsLabel)
		case !slices.ContainsFunc(slices.Collect(maps.Values(d.States)), func(s *State) bool { return s != nil && s.Until == timer }):
			return fmt.Errorf("timer %s: no state waits until it", timer)
		}
	}
	if err := d.checkTriggers(); err != nil {
		return err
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
	order, ending, unaided := d.Order(), d.ending(true), d.ending(false)
	for _, id := range slices.Sorted(maps.Keys(d.States)) {
		if !slices.Contains(order, id) {
			return fmt.Errorf("state %s: no move reaches it", id)
		} else if d.tasksLoop(id) {
			return fmt.Errorf("state %s: its task moves back to it with no wait state between, so a step would not stop", id)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(d.States)) {
		if !ending[id] {
			return fmt.Errorf("state %s: no moves from it reach an end, so its workflow cannot end", id)
		} else if len(d.States[id].On) > 0 && !unaided[id] {
			return fmt.Errorf("state %s: waits for an event, so needs a wait on time from which moves reach an end with no event, as the event may not come", id)
		}
	}
	// An event that no state waits on moves nothing, so it is a mistake, as is an effect that gives it
	for _, event := range slices.Sorted(maps.Keys(d.Events)) {
		if !slices.ContainsFunc(order, func(id string) bool { _, ok := d.States[id].On[event]; return ok }) {
			return fmt.Errorf("event %s: no state waits on it", event)
		}
	}
	return nil
}

// tasksLoop is whether moves through task states only get from a state back to it
func (d *Definition) tasksLoop(id string) bool {
	seen, todo := map[string]bool{}, []string{id}
	for len(todo) > 0 {
		at := todo[0]
		todo = todo[1:]
		for _, to := range d.States[at].Next {
			if to == id {
				return true
			} else if d.States[to].Task != "" && !seen[to] {
				seen[to] = true
				todo = append(todo, to)
			}
		}
	}
	return false
}

func (d *Definition) checkState(id string, s *State) error {
	if !snakeCase.MatchString(id) {
		return fmt.Errorf("is not snake case")
	} else if s == nil {
		return fmt.Errorf("is empty")
	}
	waits := len(s.On) > 0 || s.After != "" || s.Until != "" || s.Then != ""
	switch {
	case s.End && waits:
		return fmt.Errorf("ends, so does not wait")
	case s.End && (s.Task != "" || len(s.Next) > 0 || len(s.Effects) > 0):
		return fmt.Errorf("ends, so has no task")
	case s.Continue && !s.End:
		return fmt.Errorf("continues, so ends")
	case s.Forget && !s.Continue:
		return fmt.Errorf("forgets the workflows that continued before it, so continues")
	case s.Task != "" && !snakeCase.MatchString(s.Task):
		return fmt.Errorf("task %q is not snake case", s.Task)
	case s.Task != "" && waits:
		return fmt.Errorf("runs a task, so does not wait")
	case s.Task != "" && len(s.Next) == 0:
		return fmt.Errorf("runs a task, so needs a next state of each outcome")
	case s.Task == "" && len(s.Next) > 0:
		return fmt.Errorf("has no task, so has no next")
	case s.Task == "" && len(s.Effects) > 0:
		return fmt.Errorf("has no task, so sends no effects")
	case s.Task == "" && s.Question != "":
		return fmt.Errorf("has no task, so asks no question")
	case s.Move != "" && d.Machine == "":
		return fmt.Errorf("makes the move %s, so its workflow needs a machine", s.Move)
	case s.Move != "" && (s.Task == "" || s.Next["no"] == ""):
		return fmt.Errorf("makes the move %s, so needs a task, and a next state of \"no\" for a move the machine does not allow", s.Move)
	case strings.ContainsAny(s.Question, "\"<>|"):
		return fmt.Errorf("question has \", <, > or |, which a diagram cannot show")
	case len(s.Next) > 1 && !strings.HasSuffix(s.Question, "?"):
		return fmt.Errorf("has more than one outcome, so needs a question that ends with ?, which each outcome answers")
	case len(s.Next) == 1 && s.Question != "":
		return fmt.Errorf("has one outcome, so is an action, and asks no question")
	case s.After != "" && s.Until != "":
		return fmt.Errorf("waits after a duration or until a timer, not both")
	case (s.After != "" || s.Until != "") && s.Then == "":
		return fmt.Errorf("waits for a time, so needs then")
	case s.After == "" && s.Until == "" && s.Then != "":
		return fmt.Errorf("has then, so needs after or until")
	case s.Task == "" && !s.End && !waits:
		return fmt.Errorf("has no way out: add a task, on, after or until, or end")
	case s.Until != "" && !snakeCase.MatchString(s.Until):
		return fmt.Errorf("until timer %q is not snake case", s.Until)
	}
	if s.After != "" {
		// A step counts time in milliseconds, so a shorter wait would not wait
		var err error
		if s.wait, err = time.ParseDuration(s.After); err != nil || s.wait < time.Millisecond {
			return fmt.Errorf("after %q is not a duration of 1ms or more, as 5m", s.After)
		}
	}
	for i, effect := range s.Effects {
		if d.Effects[effect] == nil {
			return fmt.Errorf("sends %q, which is not one of its effects", effect)
		} else if slices.Index(s.Effects, effect) != i {
			return fmt.Errorf("has the effect %q two times", effect)
		}
	}
	for _, outcome := range slices.Sorted(maps.Keys(s.Next)) {
		if err := named("outcome", outcome); err != nil {
			return err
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
	for _, out := range d.Ways(s) {
		if d.States[out.To] == nil {
			return fmt.Errorf("moves by %s to %q, which is not a state", out.By, out.To)
		}
	}
	return nil
}

// checkEffect is an error if an effect's name is not snake case, it is empty, it is tried less than one time or more
// than MaxTries, it names an event there is not, or no state sends it
func (d *Definition) checkEffect(id string, e *EffectDef) error {
	switch {
	case !snakeCase.MatchString(id):
		return fmt.Errorf("is not snake case")
	case e == nil:
		return fmt.Errorf("is empty")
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

// Way is a move out of a state: by an outcome of its task, an event, or its time (after or until), with the words of
// its line in a diagram, to a state
type Way struct{ By, Label, To string }

// Ways are the moves out of a state, by outcome then by event, in the order of their names, then by its time, which
// is thus the last way of a state that has a then
func (d *Definition) Ways(s *State) []Way {
	var ways []Way
	for _, outcome := range slices.Sorted(maps.Keys(s.Next)) {
		ways = append(ways, Way{outcome, outcome, s.Next[outcome]})
	}
	for _, event := range slices.Sorted(maps.Keys(s.On)) {
		var label string
		if e := d.Events[event]; e != nil {
			label = e.Label
		}
		ways = append(ways, Way{event, label, s.On[event]})
	}
	if s.After != "" {
		ways = append(ways, Way{"after", "After " + inWords(s.After), s.Then})
	} else if s.Until != "" {
		ways = append(ways, Way{"until", d.Timers[s.Until], s.Then})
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

// ending is each state from which moves reach an end state. Without events, the moves are only by outcomes and times.
func (d *Definition) ending(events bool) map[string]bool {
	ending := map[string]bool{}
	for more := true; more; {
		more = false
		for id, s := range d.States {
			reaches := func(out Way) bool { _, isEvent := s.On[out.By]; return ending[out.To] && (events || !isEvent) }
			if !ending[id] && (s.End || slices.ContainsFunc(d.Ways(s), reaches)) {
				ending[id], more = true, true
			}
		}
	}
	return ending
}

// Order is the states a move reaches from the start, nearest first, so a diagram reads from the start
func (d *Definition) Order() []string {
	order := []string{d.Start}
	for i := 0; i < len(order); i++ {
		for _, out := range d.Ways(d.States[order[i]]) {
			if d.States[out.To] != nil && !slices.Contains(order, out.To) {
				order = append(order, out.To)
			}
		}
	}
	return order
}
