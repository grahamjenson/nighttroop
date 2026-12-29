package workflow_test

import (
	"encoding/xml"
	"io"
	"strings"
	"testing"

	"github.com/grahamjenson/nighttroop/modules/workflow"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// svgElements are the elements of an SVG picture by the name of their class, each with its attributes, and an
// error if the picture is not XML
func svgElements(t *testing.T, svg string) map[string][]map[string]string {
	t.Helper()
	elements := map[string][]map[string]string{}
	decoder := xml.NewDecoder(strings.NewReader(svg))
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			return elements
		}
		require.NoError(t, err, svg)
		if start, ok := token.(xml.StartElement); ok {
			attrs := map[string]string{}
			for _, attr := range start.Attr {
				attrs[attr.Name.Local] = attr.Value
			}
			elements[attrs["class"]] = append(elements[attrs["class"]], attrs)
		}
	}
}

// The picture of a workflow is XML. It has one box of each state, by its name, and one line of the moves from a
// state to another, by the two names: the line from the start is from "". A page marks them by these names.
func TestSVG(t *testing.T) {
	d, err := workflow.Parse([]byte(light))
	require.NoError(t, err)
	svg := workflow.SVG(d)
	elements := svgElements(t, svg)
	require.Len(t, elements["wf-diagram"], 1)
	assert.Equal(t, "light", elements["wf-diagram"][0]["data-workflow"])

	var states, moves []string
	for _, state := range elements["wf-state"] {
		states = append(states, state["data-state"])
	}
	for _, move := range elements["wf-move"] {
		moves = append(moves, move["data-from"]+">"+move["data-to"])
	}
	assert.ElementsMatch(t, []string{"off", "switch", "on", "unplugged"}, states)
	assert.ElementsMatch(t, []string{">off", "off>switch", "off>unplugged", "switch>on", "switch>off", "on>off", "on>unplugged"}, moves)

	// The labels of the moves to one state are one label, and a question is in its box
	assert.Contains(t, svg, "The light is unplugged or after 24 hours")
	assert.Contains(t, svg, "Is the power on?")
	// A line back, to a state that is before it, has corners (L): a line down is one curve (C)
	for _, back := range []string{`data-from="switch" data-to="off"><path d="M`, `data-from="on" data-to="off"><path d="M`} {
		_, after, found := strings.Cut(svg, back)
		require.True(t, found, back)
		path, _, _ := strings.Cut(after, `"`)
		assert.Contains(t, path, " L", back)
		assert.NotContains(t, path, " C", back)
	}
}

// The words of a workflow are text in the picture, not markup: a label with & does not break it. Parse refuses a
// label with < or >.
func TestSVGEscapesTheWords(t *testing.T) {
	d, err := workflow.Parse([]byte(strings.Replace(light, "label: The switch is pressed", `label: "Press & hold"`, 1)))
	require.NoError(t, err)
	svg := workflow.SVG(d)
	svgElements(t, svg)
	assert.Contains(t, svg, "Press &amp; hold")
}

// A long label is cut in the picture, and whole in its title. A state that moves to itself has a line.
func TestSVGOfALongLabelAndAMoveToItself(t *testing.T) {
	long := "The switch is pressed two times and then it is held for a while"
	yml := strings.Replace(light, "label: The switch is pressed", "label: "+long, 1)
	yml = strings.Replace(yml, "      press: off\n      unplug: unplugged\n    after: 10m", "      press: on\n      unplug: unplugged\n    after: 10m", 1)
	d, err := workflow.Parse([]byte(yml))
	require.NoError(t, err)
	svg := workflow.SVG(d)
	svgElements(t, svg)
	assert.Contains(t, svg, "<title>"+long+"</title>")
	assert.Contains(t, svg, "…")
	assert.Contains(t, svg, `data-from="on" data-to="on"`)
}
