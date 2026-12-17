package workflow

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"
)

// Input is what a step is given: the time, in milliseconds, and an event with its payload, or no event when only the
// time has passed. A step reads no clock, so the same input always gives the same step.
type Input struct {
	At      int64           `json:"at"`
	Event   string          `json:"event,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// Task is what a task state does: it reads and changes the context, and gives an outcome, which the state's next
// moves by. It must read only its context and its input, so a step is the same each time it is run.
type Task[C any] func(c *C, in Input) (Result, error)

// Timer is the time, in milliseconds, a wait state waits until, from the context as the state is entered
type Timer[C any] func(c *C, in Input) int64

// Funcs are the Go tasks and timers a workflow's YAML names
type Funcs[C any] struct {
	Tasks  map[string]Task[C]
	Timers map[string]Timer[C]
}

// Result is what a task gives: its outcome, why, in words a person reads, and the effects to send
type Result struct {
	Outcome string
	Reason  string
	Sends   []Send
	// Details are what the task did, as JSON, which its move keeps for a reader of the records, as the alarms that
	// moved. A replay compares them too.
	Details any
}

// Send is an effect a task asks to be sent, as a push or an email. A step only records it: what sends it does so
// after the step is kept, at least once, by its key.
type Send struct {
	Effect  string
	Payload any
	// Expires is how long after the step the effect can still be sent, as a push that is old news after its repeat.
	// 0 is never.
	Expires time.Duration
}

// Effect is a Send as a step records it, with a key of its own, the same each time the step is run, to send it once
type Effect struct {
	Name    string          `json:"name"`
	Key     string          `json:"key"`
	Payload json.RawMessage `json:"payload,omitempty"`
	// ExpiresAt is when, in milliseconds, it is too late to send it, if it ever is
	ExpiresAt *int64 `json:"expires_at,omitempty"`
}

// Snapshot is where a workflow is: its state, its context, the steps that moved it, when it entered its state, and
// the time it waits until, if it does
type Snapshot[C any] struct {
	State     string `json:"state"`
	Context   C      `json:"context"`
	Seq       int64  `json:"seq"`
	EnteredAt int64  `json:"entered_at"`
	WakeAt    *int64 `json:"wake_at,omitempty"`
}

// Record is a step: its input, the state it was in and moved to, each move, and the effects it sent
type Record struct {
	Version int      `json:"version"`
	Input   Input    `json:"input"`
	From    string   `json:"from"`
	To      string   `json:"to"`
	Moves   []Move   `json:"moves,omitempty"`
	Effects []Effect `json:"effects,omitempty"`
}

// Move is one move of a step: from a state to another, by an event, its time ("after" or "until"), or the outcome of
// its task, with the task's reason
type Move struct {
	From   string `json:"from"`
	To     string `json:"to"`
	By     string `json:"by"`
	Reason string `json:"reason,omitempty"`
	// Details are the details of the task's result (Result.Details)
	Details json.RawMessage `json:"details,omitempty"`
}

// maxMoves is how many moves one step makes at most, as tasks that move to each other would never stop
const maxMoves = 64

// Machine is a workflow with the Go tasks and timers its states name
type Machine[C any] struct {
	Definition *Definition
	funcs      Funcs[C]
}

// Load reads a workflow from its YAML, and is an error if a task or timer it names has no Go function, or a function
// is not named by it
func Load[C any](yml []byte, funcs Funcs[C]) (*Machine[C], error) {
	d, err := Parse(yml)
	if err != nil {
		return nil, err
	}
	tasks, timers := map[string]bool{}, map[string]bool{}
	for _, s := range d.States {
		tasks[s.Task], timers[s.Until] = true, true
	}
	delete(tasks, "")
	delete(timers, "")
	if err := same("task", tasks, funcs.Tasks); err != nil {
		return nil, fmt.Errorf("workflow %s: %w", d.Name, err)
	}
	if err := same("timer", timers, funcs.Timers); err != nil {
		return nil, fmt.Errorf("workflow %s: %w", d.Name, err)
	}
	return &Machine[C]{Definition: d, funcs: funcs}, nil
}

// same is an error if a name is not in funcs, or a func is not named
func same[F any](kind string, names map[string]bool, funcs map[string]F) error {
	for _, n := range slices.Sorted(maps.Keys(names)) {
		if _, ok := funcs[n]; !ok {
			return fmt.Errorf("%s %s has no Go function", kind, n)
		}
	}
	for _, n := range slices.Sorted(maps.Keys(funcs)) {
		if !names[n] {
			return fmt.Errorf("%s %s is not named by a state", kind, n)
		}
	}
	return nil
}

// Start moves a new workflow with a context into its start state, as a step at a time
func (m *Machine[C]) Start(c C, at int64) (Snapshot[C], Record, error) {
	s, err := clone(Snapshot[C]{Context: c})
	if err != nil {
		return s, Record{}, err
	}
	in := Input{At: at}
	rec := Record{Version: m.Definition.Version, Input: in}
	s.Seq = 1
	err = m.move(&s, m.Definition.Start, "start", "", nil, in, &rec)
	rec.To = s.State
	return s, rec, err
}

// Step moves a workflow by an input. Its time, if it has passed, moves it first, then its event, unless the state is
// event_first and the event moves it to the state its time would: then it moves once, by the event, which is newer.
// An event the state does not wait on moves it nowhere. The snapshot given is not changed, so one whose step fails is kept as it was.
func (m *Machine[C]) Step(s Snapshot[C], in Input) (Snapshot[C], Record, error) {
	rec := Record{Version: m.Definition.Version, Input: in, From: s.State, To: s.State}
	if _, ok := m.Definition.Events[in.Event]; in.Event != "" && !ok {
		return s, rec, fmt.Errorf("workflow %s: no event %q", m.Definition.Name, in.Event)
	}
	next, err := clone(s)
	if err != nil {
		return s, rec, err
	}
	next.Seq++
	state := m.Definition.States[next.State]
	if to, takes := state.On[in.Event]; next.WakeAt != nil && in.At >= *next.WakeAt && !(state.EventFirst && takes && in.Event != "" && to == state.Then) {
		by := "until"
		if state.After != "" {
			by = "after"
		}
		if err := m.move(&next, state.Then, by, "", nil, Input{At: in.At}, &rec); err != nil {
			return s, rec, err
		}
	}
	if to, ok := m.Definition.States[next.State].On[in.Event]; ok && in.Event != "" {
		if err := m.move(&next, to, in.Event, "", nil, in, &rec); err != nil {
			return s, rec, err
		}
	}
	if len(rec.Moves) == 0 {
		return s, rec, nil
	}
	rec.To = next.State
	return next, rec, nil
}

// move enters a state, by an event, a time or an outcome, and runs each task state it then moves to, until it is in a
// state that waits or ends
func (m *Machine[C]) move(s *Snapshot[C], to, by, reason string, details json.RawMessage, in Input, rec *Record) error {
	for range maxMoves {
		rec.Moves = append(rec.Moves, Move{From: s.State, To: to, By: by, Reason: reason, Details: details})
		s.State, s.EnteredAt, s.WakeAt = to, in.At, nil
		state := m.Definition.States[to]
		switch {
		case state.After != "":
			wait, _ := time.ParseDuration(state.After)
			wake := in.At + wait.Milliseconds()
			s.WakeAt = &wake
			return nil
		case state.Until != "":
			wake := m.funcs.Timers[state.Until](&s.Context, in)
			s.WakeAt = &wake
			return nil
		case state.Task == "":
			return nil
		}
		result, err := m.funcs.Tasks[state.Task](&s.Context, in)
		if err != nil {
			return fmt.Errorf("workflow %s: state %s: %w", m.Definition.Name, to, err)
		}
		if err := m.send(state, *s, result.Sends, rec); err != nil {
			return fmt.Errorf("workflow %s: state %s: %w", m.Definition.Name, to, err)
		}
		next, ok := state.Next[result.Outcome]
		if !ok {
			return fmt.Errorf("workflow %s: state %s: task %s gave outcome %q, which has no next state", m.Definition.Name, to, state.Task, result.Outcome)
		}
		details = nil
		if result.Details != nil {
			if details, err = json.Marshal(result.Details); err != nil {
				return fmt.Errorf("workflow %s: state %s: %w", m.Definition.Name, to, err)
			}
		}
		to, by, reason = next, result.Outcome, result.Reason
	}
	return fmt.Errorf("workflow %s: a step made %d moves, so its tasks move to each other", m.Definition.Name, maxMoves)
}

// send records the effects a task asked to send, each keyed by the step and its place in it
func (m *Machine[C]) send(state *State, s Snapshot[C], sends []Send, rec *Record) error {
	for _, send := range sends {
		if !slices.Contains(state.Effects, send.Effect) {
			return fmt.Errorf("task %s sent %q, which is not one of its effects", state.Task, send.Effect)
		}
		if send.Expires < 0 {
			return fmt.Errorf("task %s sent %q, which expires before it is sent", state.Task, send.Effect)
		}
		payload, err := json.Marshal(send.Payload)
		if err != nil {
			return err
		}
		key := fmt.Sprintf("%d.%d", s.Seq, len(rec.Effects))
		effect := Effect{Name: send.Effect, Key: key, Payload: payload}
		if send.Expires > 0 {
			effect.ExpiresAt = new(rec.Input.At + send.Expires.Milliseconds())
		}
		rec.Effects = append(rec.Effects, effect)
	}
	return nil
}

// clone is a snapshot as JSON gives it back, so a step runs on what would be stored, and changes nothing it was given
func clone[C any](s Snapshot[C]) (Snapshot[C], error) {
	var c Snapshot[C]
	b, err := json.Marshal(s)
	if err != nil {
		return c, fmt.Errorf("workflow: a snapshot is not JSON: %w", err)
	}
	return c, json.Unmarshal(b, &c)
}
