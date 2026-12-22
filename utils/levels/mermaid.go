package levels

import (
	"fmt"
	"strconv"
	"strings"
)

// Starts is where the level starts, in words: "at 0.9 or more", "over 1", or "below" for the first level
func (l Level) Starts() string {
	switch {
	case l.At != nil:
		return "at " + strconv.FormatFloat(*l.At, 'f', -1, 64) + " or more"
	case l.Over != nil:
		return "over " + strconv.FormatFloat(*l.Over, 'f', -1, 64)
	}
	return "below"
}

// Mermaid is the set as a Mermaid flowchart: a box for each level from the lowest, with its traits, and a line to the
// next level that says where that level starts
func (s *Set) Mermaid() string {
	var b strings.Builder
	b.WriteString("flowchart LR\n")
	for i, level := range s.Levels {
		label := level.Name
		if len(level.Traits) > 0 {
			label += "<br/>" + strings.Join(level.Traits, "<br/>")
		}
		fmt.Fprintf(&b, "    %s[\"%s\"]\n", level.Name, label)
		if i > 0 {
			fmt.Fprintf(&b, "    %s -->|\"%s\"| %s\n", s.Levels[i-1].Name, level.Starts(), level.Name)
		}
	}
	return b.String()
}
