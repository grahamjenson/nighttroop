package workflow

// This file is what a program that draws a workflow asks of its definition: the order of its states, the ways out
// of each, and what a record says in words

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Explain is a step in words, one line a move or an effect, for a person who asks why their workflow is where it is.
// A move by an answer says the question it answers.
func (d *Definition) Explain(rec Record) []string {
	when := time.UnixMilli(rec.Input.At).UTC().Format(time.DateTime)
	if rec.Refused != "" {
		return []string{fmt.Sprintf("%s: The workflow ended in %s, as its wait ended in a step that cannot be kept: %s", when, rec.From, rec.Refused)}
	}
	if len(rec.Moves) == 0 {
		event := "The time passing"
		if rec.Input.Event != "" {
			event = "The event " + rec.Input.Event
		}
		return []string{fmt.Sprintf("%s: %s did not move %s", when, event, rec.From)}
	}
	var lines []string
	for _, move := range rec.Moves {
		// No event or outcome is named start, after or until, and only a state with no task moves by an event
		var why string
		left := d.States[move.From]
		switch {
		case move.By == "start":
			why = "the workflow started"
		case move.By == "after" || move.By == "until":
			why = "its wait ended"
		case left == nil || left.Task == "":
			why = "the event " + move.By
		case left.Question != "":
			why = fmt.Sprintf("the answer to %q is %s", left.Question, move.By)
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
// name, so no name is one of Mermaid's words, as end. The line from the start has the labels of the workflow's
// triggers, if it has them: its schedule, each event that starts one, by the words of its when if it has one, and its
// request.
func Mermaid(d *Definition) string {
	var b strings.Builder
	b.WriteString("flowchart TD\n    classDef task fill:#fde68a,stroke:#b45309,color:#1c1917\n")
	b.WriteString("    classDef wait fill:#ede9fe,stroke:#7c3aed,color:#1c1917\n")
	triggers := triggerLabels(d)
	if len(triggers) > 0 {
		fmt.Fprintf(&b, "    start((\" \")) -->|\"%s\"| s_%s\n", joinLabels(triggers), d.Start)
	} else {
		fmt.Fprintf(&b, "    start((\" \")) --> s_%s\n", d.Start)
	}
	for _, id := range d.Order() {
		state := d.States[id]
		var lines []string
		if state.Task != "" && state.Task != id && state.Question == "" {
			lines = append(lines, "task "+state.Task)
		}
		if state.Move != "" {
			lines = append(lines, fmt.Sprintf("moves the %s: %s", d.Machine, state.Move))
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
		for _, out := range d.Ways(state) {
			if labels[out.To] == nil {
				tos = append(tos, out.To)
			}
			labels[out.To] = append(labels[out.To], out.Label)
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

// triggerLabels are the labels of what starts a workflow with no call from Go: its schedule, each event that starts
// one, by the words of its when if it has one, and its request
func triggerLabels(d *Definition) []string {
	var triggers []string
	if d.Triggers != nil && d.Triggers.Schedule != nil {
		triggers = append(triggers, d.Triggers.Schedule.Label)
	}
	for _, event := range slices.Sorted(maps.Keys(d.Events)) {
		if d.StartedBy(event) {
			triggers = append(triggers, cmp.Or(d.Triggers.When[event], d.Events[event].Label))
		}
	}
	if d.Triggers != nil && d.Triggers.Request != nil {
		triggers = append(triggers, d.Triggers.Request.Label)
	}
	return triggers
}
