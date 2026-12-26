package security_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/grahamjenson/nighttroop/modules/statemachine"
	"nighttroop.t1d.nz/utils/security"
)

// A generation of keys is disabled if the record says so, else the primary the server uses, else on standby. Only one
// on standby is promoted, and a promote makes the primary before it standby.
func TestAGenerationsState(t *testing.T) {
	record := security.KeySets{Primary: "2027A", Disabled: []string{"2026A"}}
	assert.Equal(t, "disabled", record.StateOf("2026A", "2027A"))
	assert.Equal(t, "primary", record.StateOf("2027A", "2027A"))
	assert.Equal(t, "standby", record.StateOf("2028A", "2027A"))
	assert.Equal(t, security.GenerationStates.Start, record.StateOf("2028A", "2027A"), "a new generation waits to be promoted")
	assert.Equal(t, "standby", record.StateOf(security.FirstGeneration, "2027A"))

	states := security.GenerationStates
	assert.Equal(t, []string{"disable", "promote"}, states.MovesFrom("standby"))
	assert.ErrorIs(t, states.Can("primary", "promote"), statemachine.ErrNotAllowed)
	assert.ErrorIs(t, states.Can("disabled", "promote"), statemachine.ErrNotAllowed)
	assert.True(t, states.Has("primary", "encrypts"))
	assert.False(t, states.Has("standby", "encrypts"))
}
