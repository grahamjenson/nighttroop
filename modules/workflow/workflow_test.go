package workflow_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grahamjenson/nighttroop/modules/statemachine"
	"github.com/grahamjenson/nighttroop/modules/workflow"
)

// light is a small workflow: a light that is off until a press, which a task turns on, or refuses when the power is
// out, and which turns itself off after 10 minutes
const light = `
name: light
version: 1
start: off
events:
  press:
    label: The switch is pressed
    description: A press of the switch
  unplug:
    label: The light is unplugged
    description: The light is unplugged, which ends it
effects:
  click:
    description: The switch clicks
states:
  off:
    on:
      press: switch
      unplug: unplugged
    after: 24h
    then: unplugged
  switch:
    question: Is the power on?
    task: switch
    effects: [click]
    next:
      "yes": on
      "no": off
  on:
    on:
      press: off
      unplug: unplugged
    after: 10m
    then: off
  unplugged:
    end: true
`

// Light is the light's context: whether the power is out, and how many times it was lit
type Light struct {
	PowerOut bool `json:"power_out"`
	Lit      int  `json:"lit"`
}

func lightFuncs(task workflow.Task[Light]) workflow.Funcs[Light] {
	return workflow.Funcs[Light]{Tasks: map[string]workflow.Task[Light]{"switch": task}}
}

func switchLight(l *Light, _ workflow.Input) (workflow.Result, error) {
	if l.PowerOut {
		return workflow.Result{Outcome: "no", Reason: "the power is out"}, nil
	}
	l.Lit++
	return workflow.Result{Outcome: "yes", Reason: "the power is on", Sends: []workflow.Send{{Effect: "click", Payload: l.Lit, Expires: time.Minute}}}, nil
}

func loadLight(t *testing.T, task workflow.Task[Light]) *workflow.Machine[Light] {
	m, err := workflow.Load([]byte(light), lightFuncs(task))
	require.NoError(t, err)
	return m
}

const minute = int64(60_000)

func press(at int64) workflow.Input { return workflow.Input{At: at, Event: "press"} }

// A YAML that cannot run is refused, with why
func TestParseRefuses(t *testing.T) {
	head := "name: w\nversion: 1\nstart: a\nevents:\n  go:\n    label: Go\nstates:\n"
	bare := "name: w\nversion: 1\nstart: a\nstates:\n"
	effect := "name: w\nversion: 1\nstart: a\neffects:\n  e:\n    description: x\nstates:\n"
	for _, tc := range []struct{ name, yml, err string }{
		{"an unknown field", head + "  a:\n    end: true\n    colour: red\n", "field colour not found"},
		{"no version", "name: w\nstart: a\nstates:\n  a:\n    end: true\n", "version of 1 or more"},
		{"a name too long for its IDs", "name: twenty_eight_letters_too_lon\nversion: 1\nstart: a\nstates:\n  a:\n    end: true\n", "at most 27 characters"},
		{"a start that is no state", "name: w\nversion: 1\nstart: b\nstates:\n  a:\n    end: true\n", `starts in "b"`},
		{"a keep that is not a time", "name: w\nversion: 1\nstart: a\nkeep: long\nstates:\n  a:\n    end: true\n", `keep "long" is not whole hours`},
		{"a keep of part of an hour", "name: w\nversion: 1\nstart: a\nkeep: 90m\nstates:\n  a:\n    end: true\n", `keep "90m" is not whole hours`},
		{"a keep of no time", "name: w\nversion: 1\nstart: a\nkeep: 0h\nstates:\n  a:\n    end: true\n", `keep "0h" is not whole hours`},
		{"a state that is not snake case", head + "  a:\n    on:\n      go: B\n  B:\n    end: true\n", "state B: is not snake case"},
		{"a move to no state", head + "  a:\n    on:\n      go: b\n", `moves by go to "b"`},
		{"an event not declared", head + "  a:\n    on:\n      stop: a\n", `waits on "stop"`},
		{"a state with no way out", head + "  a:\n    description: stuck\n", "has no way out"},
		{"a task that waits", head + "  a:\n    task: t\n    next:\n      ok: a\n    after: 1m\n    then: a\n", "runs a task, so does not wait"},
		{"a task with no next", head + "  a:\n    task: t\n", "runs a task, so needs a next state"},
		{"a task that is not snake case", head + "  a:\n    task: T\n    next:\n      ok: a\n", `task "T" is not snake case`},
		{"effects with no task", head + "  a:\n    effects: [e]\n    on:\n      go: a\n", "has no task, so sends no effects"},
		{"an end that waits", head + "  a:\n    end: true\n    on:\n      go: a\n", "ends, so does not wait"},
		{"an end with a task", head + "  a:\n    end: true\n    task: t\n", "ends, so has no task"},
		{"a loop with no end", head + "  a:\n    on:\n      go: b\n  b:\n    after: 1m\n    then: a\n", "state a: no moves from it reach an end"},
		{"a state whose moves do not reach the end", head + "  a:\n    on:\n      go: b\n    after: 1m\n    then: c\n  b:\n    after: 1m\n    then: b\n  c:\n    end: true\n",
			"state b: no moves from it reach an end"},
		{"a wait for an event with no time", head + "  a:\n    on:\n      go: z\n  z:\n    end: true\n", "state a: waits for an event, so needs a wait on time"},
		{"a wait whose time reaches an end only by an event", head + "  a:\n    on:\n      go: z\n    after: 1m\n    then: b\n  b:\n    on:\n      go: z\n    after: 1m\n    then: a\n  z:\n    end: true\n",
			"state a: waits for an event, so needs a wait on time"},
		{"a state that continues and does not end", head + "  a:\n    continue: true\n    on:\n      go: a\n", "continues, so ends"},
		{"after and until", head + "  a:\n    after: 1m\n    until: t\n    then: a\n", "not both"},
		{"after with no then", head + "  a:\n    after: 1m\n", "waits for a time, so needs then"},
		{"then with no wait", head + "  a:\n    on:\n      go: a\n    then: a\n", "has then, so needs after or until"},
		{"a duration that is not one", head + "  a:\n    after: soon\n    then: a\n", `after "soon"`},
		{"a wait under a millisecond, which would not wait", head + "  a:\n    after: 500us\n    then: a\n", `after "500us" is not a duration of 1ms or more`},
		{"a question with no task", head + "  a:\n    question: Is it on?\n    on:\n      go: a\n", "has no task, so asks no question"},
		{"two outcomes with no question", head + "  a:\n    task: t\n    next:\n      \"yes\": a\n      \"no\": b\n  b:\n    end: true\n", "needs a question"},
		{"a question with no ?", head + "  a:\n    task: t\n    question: Is it on\n    next:\n      \"yes\": a\n      \"no\": b\n  b:\n    end: true\n", "needs a question"},
		{"one outcome with a question", head + "  a:\n    task: t\n    question: Is it on?\n    next:\n      done: b\n  b:\n    end: true\n", "is an action"},
		{"a question a diagram cannot show", head + "  a:\n    task: t\n    question: Is it \"on\"?\n    next:\n      \"yes\": a\n      \"no\": b\n  b:\n    end: true\n", "cannot show"},
		{"an effect not declared", head + "  a:\n    task: t\n    effects: [e]\n    next:\n      done: b\n  b:\n    end: true\n", `sends "e"`},
		{"an effect no state sends", "name: w\nversion: 1\nstart: a\neffects:\n  e:\n    description: x\nstates:\n  a:\n    end: true\n", "effect e: no state sends it"},
		{"an effect tried too many times", "name: w\nversion: 1\nstart: a\neffects:\n  e:\n    tries: 21\nstates:\n  a:\n    task: t\n    effects: [e]\n    next:\n      done: b\n  b:\n    end: true\n", "tried 21 times"},
		{"an effect that gives an event not declared", "name: w\nversion: 1\nstart: a\neffects:\n  e:\n    sent: done\nstates:\n  a:\n    task: t\n    effects: [e]\n    next:\n      done: b\n  b:\n    end: true\n", `gives the event "done"`},
		{"an event with no label", "name: w\nversion: 1\nstart: a\nevents:\n  go:\n    description: Go\nstates:\n  a:\n    on:\n      go: a\n", "event go: needs a label"},
		{"a label a diagram cannot show", "name: w\nversion: 1\nstart: a\nevents:\n  go:\n    label: \"Go *now*\"\nstates:\n  a:\n    on:\n      go: a\n", "event go: needs a label"},
		{"a timer not declared", head + "  a:\n    until: t\n    then: a\n", `waits until "t"`},
		{"a timer with no label", "name: w\nversion: 1\nstart: a\ntimers:\n  t: \"\"\nstates:\n  a:\n    until: t\n    then: a\n", "timer t: needs a label"},
		{"a timer no state waits until", "name: w\nversion: 1\nstart: a\ntimers:\n  t: Now\nstates:\n  a:\n    end: true\n", "timer t: no state waits until it"},
		{"a state no move reaches", head + "  a:\n    end: true\n  b:\n    end: true\n", "state b: no move reaches it"},
		{"an effect two times in a state", effect + "  a:\n    task: t\n    effects: [e, e]\n    next:\n      ok: z\n  z:\n    end: true\n", `state a: has the effect "e" two times`},
		{"an outcome with a name the workflow uses", bare + "  a:\n    task: t\n    question: Q?\n    next:\n      after: z\n      ok: z\n  z:\n    end: true\n", `state a: outcome "after" has a name the workflow uses`},
		{"an event with a name the workflow uses", "name: w\nversion: 1\nstart: a\nevents:\n  until:\n    label: Until\nstates:\n  a:\n    on:\n      until: a\n", `event "until" has a name the workflow uses`},
		{"tasks that move only to each other", bare + "  a:\n    task: t\n    next:\n      ok: b\n  b:\n    task: t\n    next:\n      ok: a\n", "state a: its task moves back to it with no wait state between"},
		{"a task that moves to itself", head + "  a:\n    on:\n      go: b\n  b:\n    task: t\n    question: Again?\n    next:\n      \"yes\": b\n      \"no\": a\n", "state b: its task moves back to it"},
		{"an event no state waits on", head + "  a:\n    end: true\n", "event go: no state waits on it"},
		{"a move with no machine", bare + "  a:\n    task: t\n    move: m\n    question: Q?\n    next:\n      \"yes\": z\n      \"no\": z\n  z:\n    end: true\n", "state a: makes the move m, so its workflow needs a machine"},
		{"a move with no outcome no", "name: w\nversion: 1\nstart: a\nmachine: m\nstates:\n  a:\n    task: t\n    move: m\n    next:\n      ok: z\n  z:\n    end: true\n", `state a: makes the move m, so needs a task, and a next state of "no"`},
		{"an effect that gives an event no state waits on", "name: w\nversion: 1\nstart: a\nevents:\n  done:\n    label: Done\neffects:\n  e:\n    sent: done\nstates:\n  a:\n    task: t\n    effects: [e]\n    next:\n      ok: z\n  z:\n    end: true\n", "event done: no state waits on it"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := workflow.Parse([]byte(tc.yml))
			assert.ErrorContains(t, err, tc.err)
		})
	}
}

// Each task and timer the YAML names has a Go function, and each Go function is named
func TestLoadNeedsTheSameFuncs(t *testing.T) {
	_, err := workflow.Load([]byte(light), workflow.Funcs[Light]{})
	assert.ErrorContains(t, err, "task switch has no Go function")

	funcs := lightFuncs(switchLight)
	funcs.Timers = map[string]workflow.Timer[Light]{"dawn": func(*Light, workflow.Input) int64 { return 0 }}
	_, err = workflow.Load([]byte(light), funcs)
	assert.ErrorContains(t, err, "timer dawn is not named by a state")
}

// bulbYAML is a workflow that lights a bulb, which its state machine allows only from dark
const bulbYAML = `
name: bulb
version: 1
start: light
machine: bulb
states:
  light:
    question: Is the bulb dark?
    move: light
    task: light
    next:
      "yes": lit
      "no": refused
  lit:
    end: true
  refused:
    end: true
`

var bulbStates = statemachine.MustLoad([]byte(`
name: bulb
start: dark
states:
  dark: {}
  lit: {}
  blown: {}
moves:
  light: {from: [dark], to: lit}
  blow: {from: [dark, lit], to: blown}
`))

// Bulb is the bulb's context: its state, and how many times its task ran
type Bulb struct {
	State string `json:"state"`
	Ran   int    `json:"ran"`
}

func bulbFuncs() workflow.Funcs[Bulb] {
	return workflow.Funcs[Bulb]{
		Tasks: map[string]workflow.Task[Bulb]{"light": func(b *Bulb, _ workflow.Input) (workflow.Result, error) {
			b.Ran++
			return workflow.Result{Outcome: "yes", Reason: "it is dark"}, nil
		}},
		Machine: bulbStates, StateOf: func(b *Bulb) string { return b.State },
	}
}

// A state that makes a move of the workflow's state machine runs its task only if the machine allows the move from the
// thing's state. Else its outcome is no, and says the thing's state.
func TestAMoveIsAskedOfTheStateMachine(t *testing.T) {
	m, err := workflow.Load([]byte(bulbYAML), bulbFuncs())
	require.NoError(t, err)
	s, rec, err := m.Start(Bulb{State: "dark"}, 0)
	require.NoError(t, err)
	assert.Equal(t, "lit", s.State)
	assert.Equal(t, 1, s.Context.Ran)
	assert.Equal(t, "it is dark", rec.Moves[1].Reason)

	s, rec, err = m.Start(Bulb{State: "blown"}, 0)
	require.NoError(t, err)
	assert.Equal(t, "refused", s.State)
	assert.Zero(t, s.Context.Ran, "the task is not run")
	assert.Equal(t, workflow.Move{From: "light", To: "refused", By: "no", Reason: "the bulb is blown"}, rec.Moves[1])
	assert.Contains(t, workflow.Mermaid(m.Definition), "*moves the bulb: light*")
}

// A workflow that names a state machine is loaded with it, and each move its states make is one of the machine's
func TestLoadNeedsTheStateMachine(t *testing.T) {
	none := bulbFuncs()
	none.Machine, none.StateOf = nil, nil
	_, err := workflow.Load([]byte(bulbYAML), none)
	assert.ErrorContains(t, err, "names the state machine bulb, and its Go gives none")

	other := bulbFuncs()
	other.Machine = statemachine.MustLoad([]byte("name: lamp\nstart: dark\nstates:\n  dark: {}\nmoves:\n  light: {from: [dark], to: dark}\n"))
	_, err = workflow.Load([]byte(bulbYAML), other)
	assert.ErrorContains(t, err, "names the state machine bulb, and its Go gives lamp")

	_, err = workflow.Load([]byte(strings.Replace(bulbYAML, "move: light", "move: dim", 1)), bulbFuncs())
	assert.ErrorContains(t, err, "state light makes the move dim, which the state machine bulb does not have")

	unmoved := strings.Replace(strings.Replace(bulbYAML, "    move: light\n", "", 1), "machine: bulb\n", "", 1)
	_, err = workflow.Load([]byte(unmoved), bulbFuncs())
	assert.ErrorContains(t, err, "its Go gives a state machine, and it names none")
	_, err = workflow.Load([]byte(strings.Replace(bulbYAML, "    move: light\n", "", 1)), bulbFuncs())
	assert.ErrorContains(t, err, "names the state machine bulb, and no state makes one of its moves")
}

// A press moves the light through its task, which records the effect it sends, and its wait ends 10 minutes later
func TestStep(t *testing.T) {
	m := loadLight(t, switchLight)
	s, rec, err := m.Start(Light{}, 0)
	require.NoError(t, err)
	assert.Equal(t, workflow.Record{Version: 1, Input: workflow.Input{At: 0}, To: "off", Moves: []workflow.Move{{To: "off", By: "start"}}}, rec)

	s, rec, err = m.Step(s, press(minute))
	require.NoError(t, err)
	assert.Equal(t, "on", s.State)
	assert.Equal(t, []workflow.Move{{From: "off", To: "switch", By: "press"}, {From: "switch", To: "on", By: "yes", Reason: "the power is on"}}, rec.Moves)
	assert.Equal(t, []workflow.Effect{{Name: "click", Key: "2.0", Payload: json.RawMessage("1"), ExpiresAt: new(2 * minute)}}, rec.Effects)
	assert.Equal(t, 11*minute, *s.WakeAt)

	t.Run("the time passing before its wait ends moves it nowhere", func(t *testing.T) {
		same, rec, err := m.Step(s, workflow.Input{At: 10 * minute})
		require.NoError(t, err)
		assert.Equal(t, s, same)
		assert.Empty(t, rec.Moves)
	})

	t.Run("its wait ends before an event that comes after it", func(t *testing.T) {
		next, rec, err := m.Step(s, press(12*minute))
		require.NoError(t, err)
		assert.Equal(t, []string{"after", "press", "yes"}, []string{rec.Moves[0].By, rec.Moves[1].By, rec.Moves[2].By})
		assert.Equal(t, "on", next.State)
		assert.Equal(t, 2, next.Context.Lit)
		assert.Equal(t, "3.0", rec.Effects[0].Key)
	})

	t.Run("an event no state declares is an error", func(t *testing.T) {
		_, _, err := m.Step(s, workflow.Input{At: minute, Event: "shout"})
		assert.ErrorContains(t, err, `no event "shout"`)
	})
}

// A task that fails, gives an outcome with no next state, or sends an effect not declared, fails the step, and the
// snapshot given is as it was, though the task changed its context
func TestStepFails(t *testing.T) {
	for _, tc := range []struct {
		name string
		task workflow.Task[Light]
		err  string
	}{
		{"an error", func(l *Light, _ workflow.Input) (workflow.Result, error) {
			l.Lit = 99
			return workflow.Result{}, errors.New("broken")
		}, "broken"},
		{"no next state", func(l *Light, _ workflow.Input) (workflow.Result, error) {
			l.Lit = 99
			return workflow.Result{Outcome: "dim"}, nil
		}, `outcome "dim", which has no next state`},
		{"an effect not declared", func(l *Light, _ workflow.Input) (workflow.Result, error) {
			l.Lit = 99
			return workflow.Result{Outcome: "yes", Sends: []workflow.Send{{Effect: "bang"}}}, nil
		}, `sent "bang"`},
		{"an effect that expires before it is sent", func(l *Light, _ workflow.Input) (workflow.Result, error) {
			l.Lit = 99
			return workflow.Result{Outcome: "yes", Sends: []workflow.Send{{Effect: "click", Expires: -time.Minute}}}, nil
		}, "expires before it is sent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := loadLight(t, tc.task)
			s, _, err := m.Start(Light{}, 0)
			require.NoError(t, err)
			same, _, err := m.Step(s, press(minute))
			assert.ErrorContains(t, err, tc.err)
			assert.Equal(t, s, same)
			assert.Equal(t, 0, same.Context.Lit)
		})
	}

	t.Run("more task states in a row than a step can make moves", func(t *testing.T) {
		var chain strings.Builder
		chain.WriteString("name: w\nversion: 1\nstart: s0\nstates:\n")
		for i := range 65 {
			fmt.Fprintf(&chain, "  s%d:\n    task: t\n    next:\n      ok: s%d\n", i, i+1)
		}
		chain.WriteString("  s65:\n    end: true\n")
		m, err := workflow.Load([]byte(chain.String()), workflow.Funcs[Light]{Tasks: map[string]workflow.Task[Light]{
			"t": func(*Light, workflow.Input) (workflow.Result, error) { return workflow.Result{Outcome: "ok"}, nil },
		}})
		require.NoError(t, err)
		s, rec, err := m.Start(Light{}, 0)
		assert.ErrorContains(t, err, "workflow w: a step made 64 moves")
		assert.Equal(t, workflow.Snapshot[Light]{}, s)
		assert.Equal(t, workflow.Record{Version: 1}, rec)
	})
}

// A step that fails after a task moved it and sent an effect gives a record of only what is true: no move, no effect,
// and the state it was in
func TestStepFailsWithNoMovesOrEffects(t *testing.T) {
	yml := strings.Replace(light, "\"yes\": on", "\"yes\": second", 1) + "  second:\n    task: second\n    next:\n      done: on\n"
	m, err := workflow.Load([]byte(yml), workflow.Funcs[Light]{Tasks: map[string]workflow.Task[Light]{
		"switch": switchLight,
		"second": func(*Light, workflow.Input) (workflow.Result, error) { return workflow.Result{Outcome: "typo"}, nil },
	}})
	require.NoError(t, err)
	s, _, err := m.Start(Light{}, 0)
	require.NoError(t, err)
	same, rec, err := m.Step(s, press(minute))
	assert.ErrorContains(t, err, `outcome "typo", which has no next state`)
	assert.Equal(t, s, same)
	assert.Equal(t, workflow.Record{Version: 1, Input: press(minute), From: "off", To: "off"}, rec)
}

// A task or a timer that panics fails the step with an error, and does not stop what stepped it
func TestStepFailsWhenATaskOrTimerPanics(t *testing.T) {
	m := loadLight(t, func(*Light, workflow.Input) (workflow.Result, error) {
		var none map[string]int
		none["x"] = 1
		return workflow.Result{Outcome: "yes"}, nil
	})
	s, _, err := m.Start(Light{}, 0)
	require.NoError(t, err)
	same, rec, err := m.Step(s, press(minute))
	assert.ErrorContains(t, err, "workflow light: state switch: task panicked: assignment to entry in nil map")
	assert.Equal(t, s, same)
	assert.Empty(t, rec.Moves)

	timed, err := workflow.Load([]byte("name: w\nversion: 1\nstart: a\ntimers:\n  t: The time comes\nstates:\n  a:\n    until: t\n    then: z\n  z:\n    end: true\n"), workflow.Funcs[Light]{
		Timers: map[string]workflow.Timer[Light]{"t": func(*Light, workflow.Input) int64 { panic("no time") }}})
	require.NoError(t, err)
	_, _, err = timed.Start(Light{}, 0)
	assert.ErrorContains(t, err, "workflow w: state a: task panicked: no time")
}

// A snapshot that the definition does not match, as a row of another version or a damaged row, is an error or moves
// nowhere, and does not panic
func TestStepOfASnapshotTheDefinitionDoesNotMatch(t *testing.T) {
	m := loadLight(t, switchLight)
	_, _, err := m.Step(workflow.Snapshot[Light]{State: "gone", Seq: 3}, press(minute))
	assert.EqualError(t, err, `workflow light: no state "gone"`)
	_, _, err = m.Step(workflow.Snapshot[Light]{State: "gone", Seq: 3, WakeAt: new(int64(0))}, workflow.Input{At: minute})
	assert.EqualError(t, err, `workflow light: no state "gone"`)

	t.Run("a wake time in a state that has no then moves it nowhere", func(t *testing.T) {
		task := workflow.Snapshot[Light]{State: "switch", Seq: 3, WakeAt: new(int64(0))}
		same, rec, err := m.Step(task, workflow.Input{At: minute})
		require.NoError(t, err)
		assert.Equal(t, task, same)
		assert.Empty(t, rec.Moves)
	})
}

// A timer that gives a time that is not after now waits 1 ms, so a step at the same time does not move it again
func TestTimerInThePastWaits(t *testing.T) {
	m, err := workflow.Load([]byte("name: w\nversion: 1\nstart: a\nevents:\n  stop:\n    label: Stop\ntimers:\n  t: The time comes\n"+
		"states:\n  a:\n    on:\n      stop: z\n    until: t\n    then: b\n  b:\n    until: t\n    then: z\n  z:\n    end: true\n"), workflow.Funcs[Light]{
		Timers: map[string]workflow.Timer[Light]{"t": func(*Light, workflow.Input) int64 { return 0 }}})
	require.NoError(t, err)
	s, _, err := m.Start(Light{}, 5*minute)
	require.NoError(t, err)
	assert.Equal(t, 5*minute+1, *s.WakeAt)
	same, rec, err := m.Step(s, workflow.Input{At: 5 * minute})
	require.NoError(t, err)
	assert.Equal(t, s, same)
	assert.Empty(t, rec.Moves)
	s, _, err = m.Step(s, workflow.Input{At: 5*minute + 1})
	require.NoError(t, err)
	assert.Equal(t, 5*minute+2, *s.WakeAt)
}

// Time does not go back: an input older than when the workflow entered its state has that time, in its record too
func TestStepOfAnInputOlderThanTheState(t *testing.T) {
	m := loadLight(t, switchLight)
	s, _, err := m.Start(Light{}, 0)
	require.NoError(t, err)
	s, _, err = m.Step(s, press(100*minute))
	require.NoError(t, err)
	require.Equal(t, 110*minute, *s.WakeAt)
	off, rec, err := m.Step(s, press(minute))
	require.NoError(t, err)
	assert.Equal(t, "off", off.State)
	assert.Equal(t, 100*minute, off.EnteredAt)
	assert.Equal(t, press(100*minute), rec.Input)
}

// The records of steps replay to the same records, as JSON keeps them, and a task that now does another thing is an
// error at the first record it changes
func TestReplay(t *testing.T) {
	m := loadLight(t, switchLight)
	start, _, err := m.Start(Light{}, 0)
	require.NoError(t, err)
	var records []workflow.Record
	s := start
	for _, in := range []workflow.Input{press(minute), press(2 * minute), {At: 3 * minute}, press(4 * minute), {At: 20 * minute}} {
		var rec workflow.Record
		s, rec, err = m.Step(s, in)
		require.NoError(t, err)
		records = append(records, rec)
	}
	stored, err := json.Marshal(records)
	require.NoError(t, err)
	var kept []workflow.Record
	require.NoError(t, json.Unmarshal(stored, &kept))

	end, err := m.Replay(start, kept)
	require.NoError(t, err)
	assert.Equal(t, s, end)

	changed := loadLight(t, func(l *Light, in workflow.Input) (workflow.Result, error) {
		result, err := switchLight(l, in)
		result.Reason = "the switch was pressed"
		return result, err
	})
	_, err = changed.Replay(start, kept)
	assert.ErrorContains(t, err, "record 0 was")

	kept[1].Version = 2
	_, err = m.Replay(start, kept)
	assert.EqualError(t, err, "workflow light: record 1 is of version 2, not 1")
}

// A step is explained one line a move or effect
func TestExplain(t *testing.T) {
	m := loadLight(t, switchLight)
	s, _, err := m.Start(Light{}, 0)
	require.NoError(t, err)
	s, rec, err := m.Step(s, press(minute))
	require.NoError(t, err)
	assert.Equal(t, []string{
		"1970-01-01 00:01:00: off moved to switch, as the event press",
		"1970-01-01 00:01:00: switch moved to on, as the answer to \"Is the power on?\" is yes: the power is on",
		"1970-01-01 00:01:00: sent click (2.0)",
	}, m.Definition.Explain(rec))

	_, rec, err = m.Step(s, workflow.Input{At: 2 * minute})
	require.NoError(t, err)
	assert.Equal(t, []string{"1970-01-01 00:02:00: The time passing did not move on"}, m.Definition.Explain(rec))

	// A record of a workflow that was ended where it was says why, and is no step, so Replay does not take it
	rec.Refused = "its context is too large"
	assert.Equal(t, []string{"1970-01-01 00:02:00: The workflow ended in on, as its wait ended in a step that cannot be kept: its context is too large"},
		m.Definition.Explain(rec))
	_, err = m.Replay(s, []workflow.Record{rec})
	assert.ErrorContains(t, err, "record 0 was")
}

// An outcome with the name of the step's event is not explained as the event, as the state it left runs a task
func TestExplainAnOutcomeWithTheNameOfAnEvent(t *testing.T) {
	yml := "name: w\nversion: 1\nstart: a\nevents:\n  go:\n    label: Go\nstates:\n  a:\n    on:\n      go: b\n    after: 1m\n    then: z\n  b:\n    task: t\n    next:\n      go: z\n  z:\n    end: true\n"
	m, err := workflow.Load([]byte(yml), workflow.Funcs[Light]{Tasks: map[string]workflow.Task[Light]{
		"t": func(*Light, workflow.Input) (workflow.Result, error) { return workflow.Result{Outcome: "go"}, nil }}})
	require.NoError(t, err)
	s, _, err := m.Start(Light{}, 0)
	require.NoError(t, err)
	_, rec, err := m.Step(s, workflow.Input{At: 0, Event: "go"})
	require.NoError(t, err)
	assert.Equal(t, []string{
		"1970-01-01 00:00:00: a moved to b, as the event go",
		"1970-01-01 00:00:00: b moved to z, as it is done",
	}, m.Definition.Explain(rec))
}

// The diagram has each state from the start: a question as a diamond, with its effects, and one arrow to each state it
// moves to, labelled by the answers, or by the labels of the events and the wait in words
func TestMermaid(t *testing.T) {
	d, err := workflow.Parse([]byte(light))
	require.NoError(t, err)
	assert.Equal(t, `flowchart TD
    classDef task fill:#fde68a,stroke:#b45309,color:#1c1917
    classDef wait fill:#ede9fe,stroke:#7c3aed,color:#1c1917
    start((" ")) --> s_off
    s_off("off"):::wait
    s_off -->|"The switch is pressed"| s_switch
    s_off -->|"The light is unplugged or after 24 hours"| s_unplugged
    s_switch{"`+"`"+`Is the power on?
*sends click*`+"`"+`"}:::task
    s_switch -->|"no"| s_off
    s_switch -->|"yes"| s_on
    s_unplugged((("unplugged"))):::wait
    s_on("on"):::wait
    s_on -->|"The switch is pressed or after 10 minutes"| s_off
    s_on -->|"The light is unplugged"| s_unplugged
`, workflow.Mermaid(d))

	t.Run("an action names its task in italics when the task has another name, in Markdown and not HTML", func(t *testing.T) {
		d, err := workflow.Parse([]byte("name: w\nversion: 1\nstart: a\nstates:\n  a:\n    task: b\n    next:\n      done: z\n  z:\n    end: true\n"))
		require.NoError(t, err)
		assert.Contains(t, workflow.Mermaid(d), "    s_a[\"`a\n*task b*`\"]:::task\n")
		assert.NotContains(t, workflow.Mermaid(d), "<i>")
	})

	t.Run("a wait says its time in words, and a timer its label", func(t *testing.T) {
		d, err := workflow.Parse([]byte("name: w\nversion: 1\nstart: a\ntimers:\n  due: The time is due\nstates:\n" +
			"  a:\n    after: 90m\n    then: b\n  b:\n    until: due\n    then: c\n  c:\n    end: true\n"))
		require.NoError(t, err)
		assert.Contains(t, workflow.Mermaid(d), "    s_a -->|\"After 1 hour 30 minutes\"| s_b\n")
		assert.Contains(t, workflow.Mermaid(d), "    s_b -->|\"The time is due\"| s_c\n")
	})

	t.Run("an end state is a double circle, and a state named end is not Mermaid's end", func(t *testing.T) {
		d, err := workflow.Parse([]byte("name: w\nversion: 1\nstart: a\nevents:\n  go:\n    label: Go\nstates:\n  a:\n    on:\n      go: end\n    after: 1m\n    then: end\n  end:\n    end: true\n"))
		require.NoError(t, err)
		assert.Contains(t, workflow.Mermaid(d), "    s_a -->|\"Go or after 1 minute\"| s_end\n    s_end(((\"end\"))):::wait\n")
	})
}

// A step costs the JSON of its snapshot, two times, as it runs on a copy. BenchmarkStep moves the light by a task and
// an effect, and BenchmarkStepNoMove only copies. A step that gets much slower shows here.
func BenchmarkStep(b *testing.B) {
	m, err := workflow.Load([]byte(light), lightFuncs(switchLight))
	require.NoError(b, err)
	s, _, err := m.Start(Light{}, 0)
	require.NoError(b, err)
	b.ReportAllocs()
	for b.Loop() {
		if _, _, err := m.Step(s, press(minute)); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkStepNoMove(b *testing.B) {
	m, err := workflow.Load([]byte(light), lightFuncs(switchLight))
	require.NoError(b, err)
	s, _, err := m.Start(Light{}, 0)
	require.NoError(b, err)
	b.ReportAllocs()
	for b.Loop() {
		if _, _, err := m.Step(s, workflow.Input{At: minute}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLoad(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		if _, err := workflow.Load([]byte(light), lightFuncs(switchLight)); err != nil {
			b.Fatal(err)
		}
	}
}

// A task's details are kept on the move out of its state, so a reader of the records knows what it did
func TestMoveDetails(t *testing.T) {
	yml := "name: w\nversion: 1\nstart: a\nstates:\n  a:\n    task: count\n    next:\n      done: z\n  z:\n    end: true\n"
	m, err := workflow.Load([]byte(yml), workflow.Funcs[int]{Tasks: map[string]workflow.Task[int]{
		"count": func(n *int, _ workflow.Input) (workflow.Result, error) {
			*n++
			return workflow.Result{Outcome: "done", Details: map[string]int{"counted": *n}}, nil
		}}})
	require.NoError(t, err)
	_, rec, err := m.Start(0, 1)
	require.NoError(t, err)
	require.Len(t, rec.Moves, 2)
	assert.Nil(t, rec.Moves[0].Details)
	assert.JSONEq(t, `{"counted": 1}`, string(rec.Moves[1].Details))
}

// nightly is a workflow that a schedule triggers, as a cron job: each time of the schedule starts one, which runs its
// task and ends
const nightly = `
name: nightly
version: 1
start: sweep
triggers:
  schedule:
    cron: "0 3 * * *"
    label: Each day at 03:00 UTC
states:
  sweep:
    task: sweep
    next:
      swept: done
  done:
    end: true
`

// A schedule trigger gives the next time of its cron after a time, in UTC, and is the label of the line from the
// start in a diagram
func TestAScheduleTriggersAWorkflow(t *testing.T) {
	d, err := workflow.Parse([]byte(nightly))
	require.NoError(t, err)
	at := func(day, hour, minute int) int64 {
		return time.Date(2026, 3, day, hour, minute, 0, 0, time.UTC).UnixMilli()
	}
	schedule := d.Triggers.Schedule
	assert.Equal(t, at(2, 3, 0), schedule.Next(at(1, 12, 30)))
	assert.Equal(t, at(2, 3, 0), schedule.Next(at(2, 2, 59)))
	assert.Equal(t, at(3, 3, 0), schedule.Next(at(2, 3, 0)), "the next time is after the time given")
	assert.Contains(t, workflow.Mermaid(d), `start((" ")) -->|"Each day at 03:00 UTC"| s_sweep`)

	plain, err := workflow.Parse([]byte(light))
	require.NoError(t, err)
	assert.Nil(t, plain.Triggers)
	assert.Contains(t, workflow.Mermaid(plain), `start((" ")) --> s_off`)
}

func TestParseRefusesATrigger(t *testing.T) {
	yml := func(triggers string) string {
		return "name: w\nversion: 1\nstart: a\ntriggers:" + triggers + "\nstates:\n  a:\n    end: true\n"
	}
	for _, tc := range []struct{ name, yml, err string }{
		{"no trigger", yml(" {}"), "triggers: needs a trigger"},
		{"a trigger that is not known", yml("\n  webhook:\n    url: x"), "field webhook not found"},
		{"a cron that does not read", yml("\n  schedule:\n    cron: \"61 3 * * *\"\n    label: Each day"), `cron "61 3 * * *"`},
		{"a cron of 6 fields", yml("\n  schedule:\n    cron: \"0 0 3 * * *\"\n    label: Each day"), "is not 5 fields"},
		{"no label", yml("\n  schedule:\n    cron: \"0 3 * * *\""), "triggers: schedule: needs a label"},
		{"a timezone", yml("\n  schedule:\n    cron: \"CRON_TZ=Pacific/Auckland 0 3 * * *\"\n    label: Each day"), "its times are in UTC"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := workflow.Parse([]byte(tc.yml))
			require.ErrorContains(t, err, tc.err)
		})
	}
	for _, cron := range []string{"@hourly", "@every 10m", "*/5 * * * 1-5"} {
		_, err := workflow.Parse([]byte(yml("\n  schedule:\n    cron: \"" + cron + "\"\n    label: On its schedule")))
		require.NoError(t, err, cron)
	}
}

// An event trigger is an event that starts a workflow, and its label is on the line from the start in a diagram,
// after the schedule's
func TestAnEventTriggersAWorkflow(t *testing.T) {
	yml := func(triggers string) string {
		return "name: w\nversion: 1\nstart: a\ntriggers:\n" + triggers + "events:\n  go:\n    label: A person says go\n  stop:\n    label: Stop\n" +
			"states:\n  a:\n    on:\n      go: z\n      stop: z\n    after: 1m\n    then: z\n  z:\n    end: true\n"
	}
	d, err := workflow.Parse([]byte(yml("  events: [go]\n  schedule:\n    cron: \"@hourly\"\n    label: Each hour\n")))
	require.NoError(t, err)
	assert.True(t, d.StartedBy("go"))
	assert.False(t, d.StartedBy("stop"))
	assert.Contains(t, workflow.Mermaid(d), `start((" ")) -->|"Each hour or a person says go"| s_a`)

	plain, err := workflow.Parse([]byte(light))
	require.NoError(t, err)
	assert.False(t, plain.StartedBy("press"))

	_, err = workflow.Parse([]byte(yml("  events: [jump]\n")))
	require.ErrorContains(t, err, `triggers: events: "jump" is not one of its events`)
	_, err = workflow.Parse([]byte(yml("  events: [go, go]\n")))
	require.ErrorContains(t, err, `"go" is there two times`)

	// A when says of which payloads the event starts a workflow, by a Go function, and its words are on the line
	guarded := yml("  events: [go, stop]\n  when:\n    go: A person says go loudly\n")
	loud := map[string]func(json.RawMessage) bool{"go": func(payload json.RawMessage) bool { return string(payload) == `"LOUD"` }}
	m, err := workflow.Load([]byte(guarded), workflow.Funcs[struct{}]{StartWhen: loud})
	require.NoError(t, err)
	assert.True(t, m.Starts("go", json.RawMessage(`"LOUD"`)))
	assert.False(t, m.Starts("go", json.RawMessage(`"quiet"`)))
	assert.True(t, m.Starts("stop", nil), "an event trigger with no when starts one of any payload")
	assert.Contains(t, workflow.Mermaid(m.Definition), `start((" ")) -->|"A person says go loudly or stop"| s_a`)
	_, err = workflow.Load([]byte(guarded), workflow.Funcs[struct{}]{})
	require.ErrorContains(t, err, "triggers: when: go has no Go function")
	_, err = workflow.Load([]byte(yml("  events: [go]\n")), workflow.Funcs[struct{}]{StartWhen: loud})
	require.ErrorContains(t, err, "start when go is not in triggers: when:")
	_, err = workflow.Parse([]byte(yml("  events: [go]\n  when:\n    stop: Never\n")))
	require.ErrorContains(t, err, `triggers: when: "stop" is not one of triggers: events:`)

	// A request trigger says that a request starts the workflow, and its label is the last on the line
	d, err = workflow.Parse([]byte(yml("  events: [go]\n  request:\n    label: The person asks for it\n")))
	require.NoError(t, err)
	assert.Contains(t, workflow.Mermaid(d), `start((" ")) -->|"A person says go or the person asks for it"| s_a`)
	_, err = workflow.Parse([]byte(yml("  request: {}\n")))
	require.ErrorContains(t, err, "triggers: request: needs a label")
}

// A definition says how long its workflows are kept after they end, in whole hours, or does not say
func TestKeepFor(t *testing.T) {
	d, err := workflow.Parse([]byte("name: w\nversion: 1\nstart: a\nkeep: 72h\nstates:\n  a:\n    end: true\n"))
	require.NoError(t, err)
	assert.Equal(t, 72*time.Hour, d.KeepFor())
	d, err = workflow.Parse([]byte("name: w\nversion: 1\nstart: a\nstates:\n  a:\n    end: true\n"))
	require.NoError(t, err)
	assert.Zero(t, d.KeepFor())
}
