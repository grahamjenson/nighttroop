package statemachine

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Mermaid is the machine as a Mermaid state diagram: each state, with its traits in brackets, a line into its start, and a
// line for each move from each state it is allowed from. A state that no move leaves ends.
func (m *Machine) Mermaid() string {
	var b strings.Builder
	b.WriteString("stateDiagram-v2\n")
	for _, name := range slices.Sorted(maps.Keys(m.States)) {
		if traits := m.States[name].Traits; len(traits) > 0 {
			fmt.Fprintf(&b, "    state \"%s (%s)\" as %s\n", name, strings.Join(traits, ", "), name)
		} else {
			fmt.Fprintf(&b, "    %s\n", name)
		}
	}
	fmt.Fprintf(&b, "    [*] --> %s\n", m.Start)
	for _, name := range slices.Sorted(maps.Keys(m.Moves)) {
		move := m.Moves[name]
		for _, from := range slices.Sorted(slices.Values(move.From)) {
			fmt.Fprintf(&b, "    %s --> %s: %s\n", from, move.To, name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(m.States)) {
		if len(m.MovesFrom(name)) == 0 {
			fmt.Fprintf(&b, "    %s --> [*]\n", name)
		}
	}
	return b.String()
}
