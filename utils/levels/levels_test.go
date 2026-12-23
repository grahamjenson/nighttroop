package levels_test

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/utils/levels"
)

const ladder = `
heat:
  measure: The heat, in degrees
  traits: {warm: It is warm, hot: It is hot}
  levels:
    - {name: cold}
    - {name: mild, at: 10, traits: [warm]}
    - {name: hot, over: 10, traits: [warm, hot]}
    - {name: fire, at: 100, traits: [hot]}
`

// A number is in the highest level that it reaches: at is the number or more, and over is more than the number
func TestLevelOfANumber(t *testing.T) {
	sets, err := levels.Load([]byte(ladder))
	require.NoError(t, err)
	heat := sets["heat"]
	for value, level := range map[float64]string{-5: "cold", 9.99: "cold", 10: "mild", 10.01: "hot", 99.9: "hot", 100: "fire",
		math.Inf(1): "fire", math.Inf(-1): "cold", math.NaN(): "cold"} {
		assert.Equal(t, level, heat.Level(value), "%v", value)
	}
	assert.True(t, heat.Has("mild", "warm"))
	assert.False(t, heat.Has("fire", "warm"))
	assert.Equal(t, []string{"hot", "fire"}, heat.With("hot"))
	assert.EqualValues(t, 100, heat.Start("fire"))
	assert.Panics(t, func() { heat.Has("mild", "wet") }, "a trait that the set does not have")
	assert.Panics(t, func() { heat.Has("steam", "warm") }, "a level that the set does not have")
	assert.Panics(t, func() { levels.Of("cold") }, "a set that the file does not have")
	assert.Contains(t, heat.Mermaid(), `mild -->|"over 10"| hot`)
}

// A file that cannot be a set of levels is refused, so the server does not start with it
func TestLoadRefusesAFileThatIsNotLevels(t *testing.T) {
	for why, yml := range map[string]string{
		"one level":                  "a: {measure: m, levels: [{name: x}]}",
		"no measure":                 "a: {levels: [{name: x}, {name: y, at: 1}]}",
		"a first level with a start": "a: {measure: m, levels: [{name: x, at: 0}, {name: y, at: 1}]}",
		"a level with no start":      "a: {measure: m, levels: [{name: x}, {name: y}]}",
		"a level with two starts":    "a: {measure: m, levels: [{name: x}, {name: y, at: 1, over: 2}]}",
		"a name two times":           "a: {measure: m, levels: [{name: x}, {name: x, at: 1}]}",
		"a level below the last":     "a: {measure: m, levels: [{name: x}, {name: y, at: 2}, {name: z, at: 1}]}",
		"a level that none reaches":  "a: {measure: m, levels: [{name: x}, {name: y, over: 1}, {name: z, at: 1}]}",
		"a trait it does not have":   "a: {measure: m, levels: [{name: x}, {name: y, at: 1, traits: [t]}]}",
		"a trait at no level":        "a: {measure: m, traits: {t: T}, levels: [{name: x}, {name: y, at: 1}]}",
		"not YAML":                   "a: [",
	} {
		_, err := levels.Load([]byte(yml))
		assert.Error(t, err, why)
	}
}

// Each set of the server loads, and has what it is
func TestTheSetsOfTheServer(t *testing.T) {
	require.NotEmpty(t, levels.Names())
	for _, name := range levels.Names() {
		assert.NotEmpty(t, levels.Of(name).Description, name)
	}
}
