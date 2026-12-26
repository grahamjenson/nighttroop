package levels_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/utils/levels"
)

// Each set of the server loads, and has what it is
func TestTheSetsOfTheServer(t *testing.T) {
	require.NotEmpty(t, levels.Names())
	for _, name := range levels.Names() {
		assert.NotEmpty(t, levels.Of(name).Description, name)
	}
	assert.Panics(t, func() { levels.Of("cold") }, "a set that the file does not have")
}
