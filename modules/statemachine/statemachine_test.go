package statemachine_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grahamjenson/nighttroop/modules/statemachine"
)

const door = `name: door
start: shut
traits:
  passable: People can go through
states:
  open:
    traits: [passable]
  shut: {}
  locked: {}
moves:
  shut:
    from: [open]
    to: shut
  open:
    from: [shut]
    to: open
  lock:
    from: [shut]
    to: locked
  unlock:
    from: [locked]
    to: shut
`

// A machine says which moves are allowed from a state, where they go, which move a change of state is, and what is
// true of a state. A move it does not allow is ErrNotAllowed, and says why.
func TestAMachineAllowsOnlyItsMoves(t *testing.T) {
	m, err := statemachine.Load([]byte(door))
	require.NoError(t, err)
	to, err := m.Move("shut", "lock")
	require.NoError(t, err)
	assert.Equal(t, "locked", to)
	assert.NoError(t, m.Can("open", "shut"))
	assert.Equal(t, []string{"lock", "open"}, m.MovesFrom("shut"))
	assert.Empty(t, m.MovesFrom("nowhere"))

	err = m.Can("locked", "open")
	assert.ErrorIs(t, err, statemachine.ErrNotAllowed)
	assert.EqualError(t, err, "door: open is not allowed from locked")
	assert.EqualError(t, m.Can("open", "kick"), "door: there is no move kick")

	move, err := m.Change("locked", "shut")
	require.NoError(t, err)
	assert.Equal(t, "unlock", move)
	_, err = m.Change("locked", "open")
	assert.ErrorIs(t, err, statemachine.ErrNotAllowed)
	assert.EqualError(t, err, "door: no move from locked to open")

	assert.True(t, m.Has("open", "passable"))
	assert.False(t, m.Has("shut", "passable"))
	assert.Equal(t, []string{"open"}, m.With("passable"))
	assert.PanicsWithValue(t, `state machine door: there is no trait "pasable"`, func() { m.Has("open", "pasable") })
}

// A machine that names a state it does not have, has a state no move is from or to, has no moves, has no start, has a
// state that its moves do not reach from its start, or has a trait it does not declare or that no state has, does not load
func TestAMachineThatIsNotWholeDoesNotLoad(t *testing.T) {
	head := "name: m\nstart: a\nstates:\n  a: {}\n  b: {}\nmoves:\n"
	for _, test := range []struct{ name, yml, err string }{
		{"no moves", "name: m\nstates:\n  a: {}\n", "needs a name, states and moves"},
		{"no name", "states:\n  a: {}\nmoves:\n  go:\n    from: [a]\n    to: a\n", "needs a name"},
		{"a move to a state it does not have", head + "  go:\n    from: [a]\n    to: c\n", `move go names the state "c"`},
		{"a move from a state it does not have", head + "  go:\n    from: [c]\n    to: b\n", `move go names the state "c"`},
		{"a move from no state", head + "  go:\n    to: b\n", "move go is from no state"},
		{"a state in no move", head + "  go:\n    from: [a]\n    to: a\n", "no move is from or to the state b"},
		{"a trait it does not have", "name: m\nstart: a\nstates:\n  a: {traits: [x]}\nmoves:\n  go:\n    from: [a]\n    to: a\n",
			`the state a has the trait "x", which the machine does not have`},
		{"a trait no state has", "name: m\nstart: a\ntraits:\n  x: X\nstates:\n  a: {}\nmoves:\n  go:\n    from: [a]\n    to: a\n",
			"no state has the trait x"},
		{"no start", strings.Replace(head, "start: a\n", "", 1) + "  go:\n    from: [a]\n    to: b\n", `its start "" is not one of its states`},
		{"a start it does not have", strings.Replace(head, "start: a", "start: c", 1) + "  go:\n    from: [a]\n    to: b\n",
			`its start "c" is not one of its states`},
		{"a state the start does not reach", head + "  go:\n    from: [b]\n    to: a\n", "no moves reach the state b from its start a"},
		{"not YAML", "name: [", "state machine"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := statemachine.Load([]byte(test.yml))
			assert.ErrorContains(t, err, test.err)
		})
	}
	assert.Panics(t, func() { statemachine.MustLoad([]byte("name: m")) })
}

// A machine's diagram has each state with its traits, a line into its start, a line for each move from each state it is allowed from, and an
// end for a state that no move leaves
func TestAMachineIsDrawn(t *testing.T) {
	m, err := statemachine.Load([]byte(`
name: door
start: shut
traits:
  passable: People can go through
states:
  open: {traits: [passable]}
  shut: {}
  gone: {}
moves:
  shut: {from: [open], to: shut}
  open: {from: [shut], to: open}
  remove: {from: [open, shut], to: gone}
`))
	require.NoError(t, err)
	assert.Equal(t, `stateDiagram-v2
    gone
    state "open (passable)" as open
    shut
    [*] --> shut
    shut --> open: open
    open --> gone: remove
    shut --> gone: remove
    open --> shut: shut
    gone --> [*]
`, m.Mermaid())
}
