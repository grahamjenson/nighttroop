package workflow_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grahamjenson/nighttroop/modules/workflow"
)

type bulb struct {
	Watts int `json:"watts"`
}

type lamp struct {
	bulb
	PowerOut bool              `json:"power_out"`
	Bulbs    []*bulb           `json:"bulbs,omitempty"`
	ByRoom   map[string]bulb   `json:"by_room"`
	Raw      json.RawMessage   `json:"raw"`
	Hidden   string            `json:"-"`
	quiet    int               //nolint:unused // not written, so not in the shape
	Next     *lamp             `json:"next"`
	Any      any               `json:"any"`
	Tags     map[string]string `json:"tags"`
}

func loadLamp(t *testing.T, yml string) *workflow.Machine[lamp] {
	m, err := workflow.Load([]byte(yml), workflow.Funcs[lamp]{Tasks: map[string]workflow.Task[lamp]{
		"switch": func(*lamp, workflow.Input) (workflow.Result, error) { return workflow.Result{Outcome: "yes"}, nil },
	}})
	require.NoError(t, err)
	return m
}

// A shape has the states, each event a state waits for, the effects, and each field of the context as JSON writes it
func TestShape(t *testing.T) {
	s := loadLamp(t, light).Shape()
	assert.Equal(t, []string{"off", "on", "switch", "unplugged"}, s.States)
	assert.Equal(t, []string{"off press", "off unplug", "on press", "on unplug"}, s.Waits)
	assert.Equal(t, []string{"off", "on"}, s.Timed)
	assert.Equal(t, []string{"click"}, s.Effects)
	assert.Equal(t, map[string]string{"watts": "number", "power_out": "bool", "bulbs": "array", "bulbs[]": "object",
		"bulbs[].watts": "number", "by_room": "map", "by_room{}": "object", "by_room{}.watts": "number", "raw": "json", "next": "object", "any": "any", "tags": "map",
		"tags{}": "string"}, s.Context)
}

// A change that removes what an open workflow keeps is missing from the shape: a state, a wait, the time of a wait,
// an effect, or a context field, or a field of another JSON type. What a change adds is not.
func TestShapeMissing(t *testing.T) {
	was := loadLamp(t, light).Shape()
	added := strings.Replace(light, "effects:\n  click:", "effects:\n  hum:\n    description: It hums\n  click:", 1)
	added = strings.Replace(added, "effects: [click]", "effects: [click, hum]", 1)
	assert.Empty(t, was.Missing(loadLamp(t, added).Shape()), "an effect added is not missing")

	noWait := strings.Replace(light, "  on:\n    on:\n      press: off\n", "  on:\n    on:\n", 1)
	assert.Equal(t, []string{`wait "on press" is removed`}, was.Missing(loadLamp(t, noWait).Shape()))

	// A workflow in a state that no more waits for a time keeps a time that moves it nowhere: it is due at each run. A
	// wait for an event needs a time, so only a version recorded before that rule has such a wait.
	noTime := was
	noTime.Timed = []string{"off"}
	assert.Equal(t, []string{`timed wait "on" is removed`}, was.Missing(noTime))
	until := strings.Replace(light, "    after: 10m\n", "    until: dawn\n", 1) + "timers:\n  dawn: The sun rises\n"
	dawn, err := workflow.Load([]byte(until), workflow.Funcs[lamp]{Tasks: loadLamp(t, light).Funcs().Tasks,
		Timers: map[string]workflow.Timer[lamp]{"dawn": func(*lamp, workflow.Input) int64 { return 0 }}})
	require.NoError(t, err)
	assert.Empty(t, was.Missing(dawn.Shape()), "a wait that ends at another time still ends")

	now := was
	now.States, now.Effects = []string{"off", "switch", "unplugged"}, nil
	now.Context = map[string]string{"watts": "string", "power_out": "bool", "added": "number"}
	missing := was.Missing(now)
	assert.Contains(t, missing, `state "on" is removed`)
	assert.Contains(t, missing, `effect "click" is removed`)
	assert.Contains(t, missing, `context field "watts" is string, not number`)
	assert.Contains(t, missing, `context field "bulbs[].watts" is removed`)
	assert.NotContains(t, strings.Join(missing, "\n"), "added")

	// A version keeps what each change added, so a thing added and then removed is missing
	u := was.Union(loadLamp(t, added).Shape())
	assert.Equal(t, []string{"click", "hum"}, u.Effects)
	assert.Equal(t, []string{`effect "hum" is removed`}, u.Missing(was))
}
