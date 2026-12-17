package workflow

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// Explain is a step in words, one line a move or an effect, for a person who asks why their workflow is where it is.
// A move by an answer says the question it answers.
func (d *Definition) Explain(rec Record) []string {
	when := time.UnixMilli(rec.Input.At).UTC().Format(time.DateTime)
	if len(rec.Moves) == 0 {
		event := "The time passing"
		if rec.Input.Event != "" {
			event = "The event " + rec.Input.Event
		}
		return []string{fmt.Sprintf("%s: %s did not move %s", when, event, rec.From)}
	}
	var lines []string
	for _, move := range rec.Moves {
		var why string
		switch {
		case move.By == "start":
			why = "the workflow started"
		case move.By == "after" || move.By == "until":
			why = "its wait ended"
		case move.By == rec.Input.Event && move.Reason == "":
			why = "the event " + move.By
		case d.States[move.From] != nil && d.States[move.From].Question != "":
			why = fmt.Sprintf("the answer to %q is %s", d.States[move.From].Question, move.By)
		default:
			why = "it is done"
		}
		if move.Reason != "" {
			why += ": " + move.Reason
		}
		from := move.From
		if from == "" {
			from = "the start"
		}
		lines = append(lines, fmt.Sprintf("%s: %s moved to %s, as %s", when, from, move.To, why))
	}
	for _, effect := range rec.Effects {
		lines = append(lines, fmt.Sprintf("%s: sent %s (%s)", when, effect.Name, effect.Key))
	}
	return lines
}

// Mermaid is a workflow as a Mermaid flowchart. A question is a diamond with its question and effects in it, and each
// line out of it is labelled by its answer. An action, a task with one outcome, is a box with its name and effects, and
// its task if it has another name. Its line has no label. A wait state is a round box, and each of its lines is
// labelled by the label of its event or timer, or by its wait in words ("After 5 minutes"). The labels of the moves to
// one state are joined by "or". An end state is a double circle. Each state's node is s_ and its
// name, so no name is one of Mermaid's words, as end.
func Mermaid(d *Definition) string {
	var b strings.Builder
	b.WriteString("flowchart TD\n    classDef task fill:#fde68a,stroke:#b45309,color:#1c1917\n")
	b.WriteString("    classDef wait fill:#ede9fe,stroke:#7c3aed,color:#1c1917\n")
	fmt.Fprintf(&b, "    start((\" \")) --> s_%s\n", d.Start)
	for _, id := range d.Order() {
		state := d.States[id]
		var lines []string
		if state.Task != "" && state.Task != id && state.Question == "" {
			lines = append(lines, "task "+state.Task)
		}
		for _, effect := range state.Effects {
			lines = append(lines, "sends "+effect)
		}
		switch {
		case state.Question != "":
			fmt.Fprintf(&b, "    s_%s{%s}:::task\n", id, label(state.Question, lines))
		case state.Task != "":
			fmt.Fprintf(&b, "    s_%s[%s]:::task\n", id, label(id, lines))
		case state.End:
			fmt.Fprintf(&b, "    s_%s(((\"%s\"))):::wait\n", id, id)
		default:
			fmt.Fprintf(&b, "    s_%s(\"%s\"):::wait\n", id, id)
		}
		// The moves to one state are one line, with each of their labels
		var tos []string
		labels := map[string][]string{}
		for _, way := range d.ways(state) {
			if labels[way.to] == nil {
				tos = append(tos, way.to)
			}
			labels[way.to] = append(labels[way.to], way.label)
		}
		for _, to := range tos {
			if state.Task != "" && state.Question == "" {
				fmt.Fprintf(&b, "    s_%s --> s_%s\n", id, to)
			} else {
				fmt.Fprintf(&b, "    s_%s -->|\"%s\"| s_%s\n", id, joinLabels(labels[to]), to)
			}
		}
	}
	return b.String()
}

// joinLabels joins the labels of the moves to one state with "or", each after the first in lower case unless it
// starts with an acronym, as "The switch is pressed or after 10 minutes"
func joinLabels(labels []string) string {
	for i := 1; i < len(labels); i++ {
		if runes := []rune(labels[i]); len(runes) > 0 && (len(runes) == 1 || !unicode.IsUpper(runes[1])) {
			labels[i] = string(unicode.ToLower(runes[0])) + string(runes[1:])
		}
	}
	return strings.Join(labels, " or ")
}

// label is a node's text: its name, then each of lines in italics on a line of its own. The lines are a Mermaid
// Markdown string, not HTML, as some viewers of Mermaid show HTML tags as text.
func label(name string, lines []string) string {
	if len(lines) == 0 {
		return `"` + name + `"`
	}
	return "\"`" + name + "\n*" + strings.Join(lines, "*\n*") + "*`\""
}

// Replay steps a workflow from a snapshot by the input of each record, and is an error at the first step that is not
// the record: its definition or tasks changed what a step does, so its version needs to change
func (m *Machine[C]) Replay(s Snapshot[C], records []Record) (Snapshot[C], error) {
	for i, want := range records {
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
