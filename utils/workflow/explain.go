package workflow

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Explain is a step in words, one line a move or an effect, for a person who asks why their workflow is where it is
func Explain(rec Record) []string {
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
		default:
			why = "the outcome " + move.By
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

// Mermaid is a workflow as a Mermaid flowchart: a task state is a diamond, as it decides where to move, with its task
// and effects in it, a wait state is a box, and an end state is a double circle. Each move is labelled by its outcome,
// its event ("on ..."), or its time ("after ..." or "until ..."). Each state's node is s_ and its name, so no name is
// one of Mermaid's words, as end.
func Mermaid(d *Definition) string {
	var b strings.Builder
	b.WriteString("flowchart TD\n    classDef task fill:#fde68a,stroke:#b45309,color:#1c1917\n")
	b.WriteString("    classDef wait fill:#ede9fe,stroke:#7c3aed,color:#1c1917\n")
	fmt.Fprintf(&b, "    start((\" \")) --> s_%s\n", d.Start)
	for _, id := range d.Order() {
		state := d.States[id]
		switch {
		case state.Task != "":
			text := id + "<br/><i>task " + state.Task + "</i>"
			for _, effect := range state.Effects {
				text += "<br/><i>sends " + effect + "</i>"
			}
			fmt.Fprintf(&b, "    s_%s{\"%s\"}:::task\n", id, text)
		case state.End:
			fmt.Fprintf(&b, "    s_%s(((\"%s\"))):::wait\n", id, id)
		default:
			fmt.Fprintf(&b, "    s_%s(\"%s\"):::wait\n", id, id)
		}
		// The moves to one state are one arrow, with each of their labels
		var tos []string
		labels := map[string][]string{}
		for _, way := range d.ways(state) {
			if labels[way.to] == nil {
				tos = append(tos, way.to)
			}
			labels[way.to] = append(labels[way.to], way.label)
		}
		for _, to := range tos {
			fmt.Fprintf(&b, "    s_%s -->|\"%s\"| s_%s\n", id, strings.Join(labels[to], ", "), to)
		}
	}
	return b.String()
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
