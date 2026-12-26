package workflow

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/grahamjenson/nighttroop/modules/statemachine"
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

// Funcs are the Go tasks and timers a workflow's YAML names, and the state machine whose moves its move states make,
// with the state of the thing in a context
type Funcs[C any] struct {
	Tasks  map[string]Task[C]
	Timers map[string]Timer[C]
	// StartWhen has, for each event of triggers: when:, whether an event of that payload starts a workflow
	StartWhen map[string]func(payload json.RawMessage) bool
	Machine   *statemachine.Machine
	StateOf   func(c *C) string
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

// Effect is a Send as a step records it, with a key of its own, the same each time the step is run. It is sent at
// least once, so its sender uses the key to do its work one time.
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
	// Refused is why what keeps the workflows ended this one where it was, with no step: its wait ended in a step
	// that cannot be kept. No step gives it, so Replay does not take such a record.
	Refused string `json:"refused,omitempty"`
}

// Read is whether a step read its event: a move by it from a state that waits on it. A step whose wait on time ended
// the workflow first did not read it.
func (d *Definition) Read(rec Record) bool {
	return slices.ContainsFunc(rec.Moves, func(m Move) bool {
		_, waits := d.States[m.From].On[m.By]
		return m.By == rec.Input.Event && waits
	})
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

// maxMoves is how many moves one step makes at most. Parse refuses tasks that move to each other, so this stops only
// a workflow with more task states in a row than this.
const maxMoves = 64

// Machine is a workflow with the Go tasks and timers its states name
type Machine[C any] struct {
	Definition *Definition
	funcs      Funcs[C]
}

// Funcs are the Go tasks and timers of the workflow, by their names in its YAML
func (m *Machine[C]) Funcs() Funcs[C] { return m.funcs }

// Starts is whether an event of a payload starts a workflow of a thing that has none open: it is one of the event
// triggers, and its when, if it has one, says so
func (m *Machine[C]) Starts(event string, payload json.RawMessage) bool {
	when := m.funcs.StartWhen[event]
	return m.Definition.StartedBy(event) && (when == nil || when(payload))
}

// Load reads a workflow from its YAML, and is an error if a task, timer or when it names has no Go function, a function is
// not named by it, or it is not the machine its Go gives, or a move it makes is not one of the machine's
func Load[C any](yml []byte, funcs Funcs[C]) (*Machine[C], error) {
	d, err := Parse(yml)
	if err != nil {
		return nil, err
	}
	if err := moves(d, funcs); err != nil {
		return nil, fmt.Errorf("workflow %s: %w", d.Name, err)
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
	var when map[string]string
	if d.Triggers != nil {
		when = d.Triggers.When
	}
	for _, event := range slices.Sorted(maps.Keys(when)) {
		if funcs.StartWhen[event] == nil {
			return nil, fmt.Errorf("workflow %s: triggers: when: %s has no Go function", d.Name, event)
		}
	}
	for _, event := range slices.Sorted(maps.Keys(funcs.StartWhen)) {
		if _, ok := when[event]; !ok {
			return nil, fmt.Errorf("workflow %s: start when %s is not in triggers: when:", d.Name, event)
		}
	}
	return &Machine[C]{Definition: d, funcs: funcs}, nil
}

// moves is an error if the workflow's machine is not the one its Go gives, with the state of a context, or a move a
// state makes is not one of the machine's
func moves[C any](d *Definition, funcs Funcs[C]) error {
	switch {
	case d.Machine == "" && (funcs.Machine != nil || funcs.StateOf != nil):
		return fmt.Errorf("its Go gives a state machine, and it names none")
	case d.Machine == "":
		return nil
	case funcs.Machine == nil || funcs.StateOf == nil:
		return fmt.Errorf("names the state machine %s, and its Go gives none, or no state of a context", d.Machine)
	case funcs.Machine.Name != d.Machine:
		return fmt.Errorf("names the state machine %s, and its Go gives %s", d.Machine, funcs.Machine.Name)
	}
	made := false
	for _, id := range slices.Sorted(maps.Keys(d.States)) {
		if move := d.States[id].Move; move != "" {
			if _, ok := funcs.Machine.Moves[move]; !ok {
				return fmt.Errorf("state %s makes the move %s, which the state machine %s does not have", id, move, d.Machine)
			}
			made = true
		}
	}
	if !made {
		return fmt.Errorf("names the state machine %s, and no state makes one of its moves", d.Machine)
	}
	return nil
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

// Start moves a new workflow with a context into its start state, as a step at a time. If it fails, the snapshot is
// empty and the record has no move.
func (m *Machine[C]) Start(c C, at int64) (Snapshot[C], Record, error) {
	in := Input{At: at}
	none := Record{Version: m.Definition.Version, Input: in}
	rec := none
	s, err := m.clone(Snapshot[C]{Context: c, Seq: 1})
	if err == nil {
		err = m.move(&s, m.Definition.Start, "start", "", nil, in, &rec)
	}
	if err != nil {
		return Snapshot[C]{}, none, err
	}
	rec.To = s.State
	return s, rec, nil
}

// Step moves a workflow by an input. Its time, if it has passed, moves it first, then its event. An event the state
// does not wait on moves it nowhere. Time does not go back: an input older than when the workflow entered its state
// has that time. The snapshot given is not changed. A step that fails, or moves nowhere, gives the snapshot as it
// was and a record with no move and no effect.
func (m *Machine[C]) Step(s Snapshot[C], in Input) (Snapshot[C], Record, error) {
	in.At = max(in.At, s.EnteredAt)
	none := Record{Version: m.Definition.Version, Input: in, From: s.State, To: s.State}
	next, rec, err := m.step(s, in, none)
	if err != nil || len(rec.Moves) == 0 {
		return s, none, err
	}
	rec.To = next.State
	return next, rec, nil
}

// step is a Step on a copy of the snapshot, with each move and effect added to the record
func (m *Machine[C]) step(s Snapshot[C], in Input, rec Record) (Snapshot[C], Record, error) {
	state := m.Definition.States[s.State]
	if state == nil {
		return s, rec, fmt.Errorf("workflow %s: no state %q", m.Definition.Name, s.State)
	}
	if _, ok := m.Definition.Events[in.Event]; in.Event != "" && !ok {
		return s, rec, fmt.Errorf("workflow %s: no event %q", m.Definition.Name, in.Event)
	}
	next, err := m.clone(s)
	if err != nil {
		return s, rec, err
	}
	next.Seq++
	if state.Then != "" && next.WakeAt != nil && in.At >= *next.WakeAt {
		outs := m.Definition.Ways(state)
		timed := outs[len(outs)-1]
		if err := m.move(&next, timed.To, timed.By, "", nil, Input{At: in.At}, &rec); err != nil {
			return s, rec, err
		}
	}
	if to, ok := m.Definition.States[next.State].On[in.Event]; ok {
		if err := m.move(&next, to, in.Event, "", nil, in, &rec); err != nil {
			return s, rec, err
		}
	}
	return next, rec, nil
}

// move enters a state, by an event, a time or an outcome, and runs each task state it then moves to, until it is in a
// state that waits or ends. A task or timer that panics is an error, so the step fails as from any other error.
func (m *Machine[C]) move(s *Snapshot[C], to, by, reason string, details json.RawMessage, in Input, rec *Record) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("workflow %s: state %s: task panicked: %v", m.Definition.Name, to, r)
		}
	}()
	for range maxMoves {
		rec.Moves = append(rec.Moves, Move{From: s.State, To: to, By: by, Reason: reason, Details: details})
		s.State, s.EnteredAt, s.WakeAt = to, in.At, nil
		state := m.Definition.States[to]
		switch {
		case state.After != "":
			s.WakeAt = new(in.At + state.wait.Milliseconds())
			return nil
		case state.Until != "":
			// A timer that gives a time that is not after now waits 1 ms, so each wait ends after it starts
			s.WakeAt = new(max(m.funcs.Timers[state.Until](&s.Context, in), in.At+1))
			return nil
		case state.Task == "":
			return nil
		}
		result, err := m.task(state, s, in)
		if err != nil {
			return fmt.Errorf("workflow %s: state %s: %w", m.Definition.Name, to, err)
		}
		if err := m.send(state, s.Seq, result.Sends, rec); err != nil {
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
	return fmt.Errorf("workflow %s: a step made %d moves, which is the most a step can make", m.Definition.Name, maxMoves)
}

// task runs a state's task, unless the state's move is not allowed from the thing's state: then the outcome is "no"
func (m *Machine[C]) task(state *State, s *Snapshot[C], in Input) (Result, error) {
	if state.Move != "" {
		if thing := m.funcs.StateOf(&s.Context); m.funcs.Machine.Can(thing, state.Move) != nil {
			return Result{Outcome: "no", Reason: fmt.Sprintf("the %s is %s", m.Definition.Machine, thing)}, nil
		}
	}
	return m.funcs.Tasks[state.Task](&s.Context, in)
}

// send records the effects a task asked to send, each keyed by the seq of the step and its place in it
func (m *Machine[C]) send(state *State, seq int64, sends []Send, rec *Record) error {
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
		effect := Effect{Name: send.Effect, Key: fmt.Sprintf("%d.%d", seq, len(rec.Effects)), Payload: payload}
		if send.Expires > 0 {
			effect.ExpiresAt = new(rec.Input.At + send.Expires.Milliseconds())
		}
		rec.Effects = append(rec.Effects, effect)
	}
	return nil
}

// clone is a snapshot as JSON gives it back, so a step runs on what would be stored, and changes nothing it was given
func (m *Machine[C]) clone(s Snapshot[C]) (Snapshot[C], error) {
	var c Snapshot[C]
	b, err := json.Marshal(s)
	if err == nil {
		err = json.Unmarshal(b, &c)
	}
	if err != nil {
		return c, fmt.Errorf("workflow %s: a snapshot is not JSON: %w", m.Definition.Name, err)
	}
	return c, nil
}

// Replay steps a workflow from a snapshot by the input of each record, and is an error at the first step that is not
// the record: its definition or tasks changed what a step does, so its version needs to change. A record of another
// version is an error, as the machine of that version replays it.
func (m *Machine[C]) Replay(s Snapshot[C], records []Record) (Snapshot[C], error) {
	for i, want := range records {
		if want.Version != m.Definition.Version {
			return s, fmt.Errorf("workflow %s: record %d is of version %d, not %d", m.Definition.Name, i, want.Version, m.Definition.Version)
		}
		next, got, err := m.Step(s, want.Input)
		if err != nil {
			return s, fmt.Errorf("workflow %s: record %d: %w", m.Definition.Name, i, err)
		}
		wantJSON, _ := json.Marshal(want)
		gotJSON, err := json.Marshal(got)
		if err != nil || !bytes.Equal(wantJSON, gotJSON) {
			return s, fmt.Errorf("workflow %s: record %d was %s, and is now %s", m.Definition.Name, i, wantJSON, gotJSON)
		}
		s = next
	}
	return s, nil
}
