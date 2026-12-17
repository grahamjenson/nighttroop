package workflow_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/utils/workflow"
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
effects:
  click:
    description: The switch clicks
states:
  off:
    on:
      press: switch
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
    after: 10m
    then: off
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
	for _, tc := range []struct{ name, yml, err string }{
		{"an unknown field", head + "  a:\n    end: true\n    colour: red\n", "field colour not found"},
		{"no version", "name: w\nstart: a\nstates:\n  a:\n    end: true\n", "version of 1 or more"},
		{"a start that is no state", "name: w\nversion: 1\nstart: b\nstates:\n  a:\n    end: true\n", `starts in "b"`},
		{"a state that is not snake case", head + "  a:\n    on:\n      go: B\n  B:\n    end: true\n", "state B: is not snake case"},
		{"a move to no state", head + "  a:\n    on:\n      go: b\n", `moves by go to "b"`},
		{"an event not declared", head + "  a:\n    on:\n      stop: a\n", `waits on "stop"`},
		{"a state with no way out", head + "  a:\n    description: stuck\n", "has no way out"},
		{"a task that waits", head + "  a:\n    task: t\n    next:\n      ok: a\n    after: 1m\n    then: a\n", "runs a task"},
		{"a task with no next", head + "  a:\n    task: t\n", "runs a task"},
		{"effects with no task", head + "  a:\n    effects: [e]\n    on:\n      go: a\n", "has no task"},
		{"an end that waits", head + "  a:\n    end: true\n    on:\n      go: a\n", "ends, so"},
		{"after and until", head + "  a:\n    after: 1m\n    until: t\n    then: a\n", "not both"},
		{"after with no then", head + "  a:\n    after: 1m\n", "needs then"},
		{"then with no wait", head + "  a:\n    on:\n      go: a\n    then: a\n", "needs then"},
		{"a duration that is not one", head + "  a:\n    after: soon\n    then: a\n", `after "soon"`},
		{"a question with no task", head + "  a:\n    question: Is it on?\n    on:\n      go: a\n", "has no task"},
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

	t.Run("tasks that move to each other", func(t *testing.T) {
		loop := "name: w\nversion: 1\nstart: a\nstates:\n  a:\n    task: t\n    next:\n      ok: b\n  b:\n    task: t\n    next:\n      ok: a\n"
		m, err := workflow.Load([]byte(loop), workflow.Funcs[Light]{Tasks: map[string]workflow.Task[Light]{
			"t": func(*Light, workflow.Input) (workflow.Result, error) { return workflow.Result{Outcome: "ok"}, nil },
		}})
		require.NoError(t, err)
		_, _, err = m.Start(Light{}, 0)
		assert.ErrorContains(t, err, "64 moves")
	})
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
    s_switch{"`+"`"+`Is the power on?
*sends click*`+"`"+`"}:::task
    s_switch -->|"no"| s_off
    s_switch -->|"yes"| s_on
    s_on("on"):::wait
    s_on -->|"The switch is pressed or after 10 minutes"| s_off
`, workflow.Mermaid(d))

	t.Run("an action names its task in italics when the task has another name, in Markdown and not HTML", func(t *testing.T) {
		d, err := workflow.Parse([]byte("name: w\nversion: 1\nstart: a\nevents:\n  go:\n    label: Go\nstates:\n  a:\n    task: b\n    next:\n      done: z\n  z:\n    end: true\n"))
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
		d, err := workflow.Parse([]byte("name: w\nversion: 1\nstart: a\nevents:\n  go:\n    label: Go\nstates:\n  a:\n    on:\n      go: end\n  end:\n    end: true\n"))
		require.NoError(t, err)
		assert.Contains(t, workflow.Mermaid(d), "    s_a -->|\"Go\"| s_end\n    s_end(((\"end\"))):::wait\n")
	})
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
