package workflow

import (
	"cmp"
	"fmt"
	"html"
	"slices"
	"strings"
)

// The sizes of an SVG diagram, in its units, which are pixels at its own size
const (
	svgNodeWidth = 190.0 // each state's box
	svgLine      = 15.0  // one line of text
	svgGapX      = 36.0  // between the boxes of a row
	svgGapY      = 100.0 // between rows, where the labels of the lines are
	svgPad       = 16.0  // around the diagram
	svgSide      = 28.0  // at the right, for the lines that go back up, and for each of them svgLane more
	svgLane      = 10.0
	svgPass      = 26.0 // the width a line keeps in a row that it goes past
	svgWrap      = 28   // the most characters of a line of text in a box
	svgLabel     = 30   // the most characters of the label of a line
)

type svgNode struct {
	id         string   // the name of its state, or "" for where a line goes past a row
	lines      []string // its name, then its question
	row        int
	x, y, w, h float64    // its box: the left, the top, the width and the height
	above      []*svgNode // what a line down comes from to it, and below, what one goes to from it
	below      []*svgNode
}

func (n *svgNode) middle() float64 { return n.x + n.w/2 }

// svgEdge is the moves from a state to another as one line, with the label of each
type svgEdge struct {
	from, to  string
	labels    []string
	label     string
	side, nth int        // its label is at the left (-1) or the right (1) of its start, or under it, on the nth line
	back      bool       // to a state that is before it on the way from the start, or to itself
	past      []*svgNode // where it goes past each row between the two
}

// SVG is a workflow as an SVG picture, to show in a page with no script and no other library. It reads from the
// top: the start is a dot, each state is a box, and each move is a line with an arrow and the words of its label,
// as Mermaid gives them. A task is an amber box, with its question if it asks one. A wait state is a violet box
// with round ends, and an end state has a double border. A state is in a row below each state that moves to it, so
// the lines go down. A line back to a state that is before it goes up the right side, with corners.
//
// A page can mark the picture with CSS or script by what the elements carry:
//   - a state is <g class="wf-state" data-state="NAME">, and its box is the first child;
//   - a move is <g class="wf-move" data-from="NAME" data-to="NAME">, and the start is from "";
//   - the picture is <svg class="wf-diagram" data-workflow="NAME">.
func SVG(d *Definition) string {
	nodes, rows, edges := svgLayout(d)
	width, height, backs := 0.0, 0.0, 0
	for _, row := range rows {
		for _, n := range row {
			width, height = max(width, n.x+n.w), max(height, n.y+n.h)
		}
	}
	for _, e := range edges {
		if e.back {
			backs++
		}
	}
	lane := width + svgSide // the first line back goes up here
	width, height = lane+float64(backs)*svgLane+svgPad, height+svgPad
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" class="wf-diagram" data-workflow="%s" viewBox="0 0 %.0f %.0f" width="%.0f" height="%.0f" role="img" aria-label="%s" font-family="ui-sans-serif, system-ui, sans-serif" font-size="12">`,
		d.Name, width, height, width, height, html.EscapeString(d.Name))
	// The arrow keeps its size if a page makes its line thick to mark it (userSpaceOnUse)
	b.WriteString(`<defs><marker id="wf-arrow-` + d.Name + `" viewBox="0 0 10 10" refX="9" refY="5" markerUnits="userSpaceOnUse" markerWidth="9" markerHeight="9" orient="auto-start-reverse"><path d="M0,0 L10,5 L0,10 z" fill="#57534e"/></marker></defs>`)

	start := nodes[d.Start]
	dot := &svgNode{x: start.middle() - 6, y: svgPad, w: 12, h: 12}
	svgDown(&b, d, &svgEdge{to: d.Start, label: joinLabels(triggerLabels(d))}, dot, start)
	fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="6" fill="#1c1917"/>`, dot.x+6, dot.y+6)
	back := 0
	for _, e := range edges {
		if e.back {
			svgBack(&b, d, e, nodes[e.from], nodes[e.to], lane+float64(back)*svgLane, back)
			back++
		} else {
			svgDown(&b, d, e, nodes[e.from], nodes[e.to])
		}
	}
	for _, id := range d.Order() {
		svgState(&b, d.States[id], nodes[id])
	}
	b.WriteString(`</svg>`)
	return b.String()
}

// svgLayout gives each state its box, and each line its way.
//   - A move to a state that is before it on the way from the start, or to itself, is a line back. The others go down.
//   - A state is in the row after the last of the states that move down to it.
//   - A line down past a row keeps a place in that row, so it does not go through a box.
//   - In a row, the boxes and the places are in the order of the middle of what is above them, so few lines cross.
func svgLayout(d *Definition) (map[string]*svgNode, [][]*svgNode, []*svgEdge) {
	nodes := map[string]*svgNode{}
	var edges []*svgEdge
	for _, id := range d.Order() {
		n := &svgNode{id: id, lines: []string{id}, w: svgNodeWidth}
		if question := d.States[id].Question; question != "" {
			n.lines = append(n.lines, svgWrapText(question, svgWrap)...)
		}
		n.h = float64(len(n.lines))*svgLine + 14
		nodes[id] = n
	}
	// The moves to one state are one line. A walk from the start finds the lines back: to a state the walk is in.
	const walking, walked = 1, 2
	seen := map[string]int{}
	var order []string // each state after the states it moves down to
	var walk func(id string)
	walk = func(id string) {
		seen[id] = walking
		state := d.States[id]
		byTo := map[string]*svgEdge{}
		for _, out := range d.Ways(state) {
			e := byTo[out.To]
			if e == nil {
				e = &svgEdge{from: id, to: out.To, back: seen[out.To] == walking}
				byTo[out.To], edges = e, append(edges, e)
				if seen[out.To] == 0 {
					walk(out.To)
				}
			}
			if state.Task == "" || state.Question != "" { // the line of an action has no label
				e.labels = append(e.labels, out.Label)
			}
		}
		seen[id], order = walked, append(order, id)
	}
	walk(d.Start)
	for _, e := range edges {
		e.label = joinLabels(e.labels)
	}
	slices.Reverse(order)
	last := 0
	for _, id := range order {
		for _, e := range edges {
			if e.from == id && !e.back {
				nodes[e.to].row = max(nodes[e.to].row, nodes[id].row+1)
				last = max(last, nodes[e.to].row)
			}
		}
	}
	rows := make([][]*svgNode, last+1)
	for _, id := range d.Order() {
		rows[nodes[id].row] = append(rows[nodes[id].row], nodes[id])
	}
	downs := map[string][]*svgEdge{}
	for _, e := range edges {
		if e.back {
			continue
		}
		downs[e.from] = append(downs[e.from], e)
		above := nodes[e.from]
		link := func(n *svgNode) {
			above.below, n.above = append(above.below, n), append(n.above, above)
			above = n
		}
		for row := above.row + 1; row < nodes[e.to].row; row++ {
			pass := &svgNode{row: row, w: svgPass}
			rows[row], e.past = append(rows[row], pass), append(e.past, pass)
			link(pass)
		}
		link(nodes[e.to])
	}
	// Each row is put in the order of the middles of what is above it, each box as near as it can be to that middle,
	// then of what is below it, some times, so a line that goes past rows is near straight
	middle := func(n *svgNode, of []*svgNode) float64 {
		if len(of) == 0 {
			return n.middle()
		}
		sum := 0.0
		for _, o := range of {
			sum += o.middle()
		}
		return sum / float64(len(of))
	}
	place := func(row []*svgNode, want func(*svgNode) float64) {
		wants := map[*svgNode]float64{}
		for _, n := range row {
			wants[n] = want(n)
		}
		slices.SortStableFunc(row, func(a, b *svgNode) int { return cmp.Compare(wants[a], wants[b]) })
		x, off := -1e9, 0.0
		for _, n := range row {
			n.x = max(wants[n]-n.w/2, x)
			x, off = n.x+n.w+svgGapX, off+n.middle()-wants[n]
		}
		for _, n := range row { // as a row, as far to the right of where its boxes want to be as to the left
			n.x -= off / float64(len(row))
		}
	}
	for range 4 {
		for _, row := range rows {
			place(row, func(n *svgNode) float64 { return middle(n, n.above) })
		}
		for i := len(rows) - 2; i >= 0; i-- {
			place(rows[i], func(n *svgNode) float64 { return middle(n, n.below) })
		}
	}
	for _, row := range rows {
		place(row, func(n *svgNode) float64 { return middle(n, n.above) })
	}
	left, y := 1e9, svgPad+12+22
	for _, row := range rows {
		left = min(left, row[0].x)
	}
	for _, row := range rows {
		tallest := 0.0
		for _, n := range row {
			tallest = max(tallest, n.h)
		}
		for _, n := range row {
			n.x, n.y = n.x-left+svgPad, y
			if n.id == "" {
				n.h = tallest
			}
		}
		y += tallest + svgGapY
	}
	// The label of a line down is at the side of the start that the line goes to. Of the lines to one side, the one
	// that goes the farthest has the lowest label, where the lines are apart. A line that goes straight down has its
	// label under the others.
	for _, of := range downs {
		first := func(e *svgEdge) float64 {
			if len(e.past) > 0 {
				return e.past[0].middle()
			}
			return nodes[e.to].middle()
		}
		slices.SortStableFunc(of, func(a, b *svgEdge) int { return cmp.Compare(first(a), first(b)) })
		var left, right, straight []*svgEdge
		for _, e := range of {
			switch dx := first(e) - nodes[e.from].middle(); {
			case dx < -12:
				left = append(left, e)
			case dx > 12:
				right = append([]*svgEdge{e}, right...)
			default:
				straight = append(straight, e)
			}
		}
		for i, e := range left {
			e.side, e.nth = -1, len(left)-1-i
		}
		for i, e := range right {
			e.side, e.nth = 1, len(right)-1-i
		}
		for i, e := range straight {
			e.nth = max(len(left), len(right)) + i
		}
	}
	return nodes, rows, edges
}

// svgState writes a state: its box, its name in bold, and its question
func svgState(b *strings.Builder, state *State, n *svgNode) {
	fill, stroke, radius := "#fde68a", "#b45309", 6.0 // a task
	if state.Task == "" {
		fill, stroke, radius = "#ede9fe", "#7c3aed", n.h/2
	}
	fmt.Fprintf(b, `<g class="wf-state" data-state="%s">`, n.id)
	fmt.Fprintf(b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f" fill="%s" stroke="%s" stroke-width="1.5"/>`, n.x, n.y, n.w, n.h, radius, fill, stroke)
	if state.End {
		fmt.Fprintf(b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f" fill="none" stroke="%s" stroke-width="1"/>`, n.x+3, n.y+3, n.w-6, n.h-6, max(radius-3, 0), stroke)
	}
	if state.Description != "" {
		fmt.Fprintf(b, `<title>%s</title>`, html.EscapeString(strings.Join(strings.Fields(state.Description), " ")))
	}
	for i, line := range n.lines {
		weight := `font-weight="600"`
		if i > 0 {
			weight = `font-size="11"`
		}
		fmt.Fprintf(b, `<text x="%.1f" y="%.1f" text-anchor="middle" fill="#1c1917" %s>%s</text>`, n.x+n.w/2, n.y+18+float64(i)*svgLine, weight, html.EscapeString(line))
	}
	b.WriteString(`</g>`)
}

// svgDown writes a line down, from the bottom of a box to the top of another, through its place in each row it
// goes past, with its label on its first part
func svgDown(b *strings.Builder, d *Definition, e *svgEdge, a, z *svgNode) {
	x, y := a.middle(), a.y+a.h
	path := fmt.Sprintf("M%.1f,%.1f", x, y)
	curve := func(x2, y2 float64) {
		path += fmt.Sprintf(" C%.1f,%.1f %.1f,%.1f %.1f,%.1f", x, (y+y2)/2, x2, (y+y2)/2, x2, y2)
		x, y = x2, y2
	}
	for _, pass := range e.past {
		curve(pass.middle(), pass.y)
		path += fmt.Sprintf(" L%.1f,%.1f", x, pass.y+pass.h)
		y = pass.y + pass.h
	}
	curve(z.middle(), z.y)
	// The label is under the box the line leaves, in the top half of the space between the rows, at its side
	// (svgLayout). The lines back are in the bottom half.
	svgLineOf(b, d, e, path, a.middle()+float64(e.side)*12, a.y+a.h+15+float64(e.nth)*12)
}

// svgBack writes a line back: up from the top of a box, across to its lane at the right, up or down the lane, and
// across to the top of the other box. Its label is at the end of its first part, next to its lane. The n-th
// line back is a little higher over its rows than the one before, so two do not lie on each other.
func svgBack(b *strings.Builder, d *Definition, e *svgEdge, a, z *svgNode, lane float64, n int) {
	lift := 10 + float64(n%4)*11
	x1, x2 := a.middle()+a.w/4, z.middle()+z.w/4
	y1, y2 := a.y-lift, z.y-lift-4
	if a == z { // to itself: out of its right side, and back in
		x1, y1, x2, y2 = a.x+a.w, a.y+a.h/2-7, a.x+a.w, a.y+a.h/2+7
		path := fmt.Sprintf("M%.1f,%.1f C%.1f,%.1f %.1f,%.1f %.1f,%.1f", x1, y1, x1+44, y1-22, x2+44, y2+22, x2, y2)
		svgLineOf(b, d, e, path, x1+16, y1-16)
		return
	}
	path := fmt.Sprintf("M%.1f,%.1f L%.1f,%.1f L%.1f,%.1f L%.1f,%.1f L%.1f,%.1f L%.1f,%.1f", x1, a.y, x1, y1, lane, y1, lane, y2, x2, y2, x2, z.y)
	svgLineOf(b, d, e, path, lane-6, y1-5)
}

// svgLineOf writes the line of a move by its path, and its label with its middle at a point, cut to svgLabel
// characters: the whole label is its title
func svgLineOf(b *strings.Builder, d *Definition, e *svgEdge, path string, x, y float64) {
	fmt.Fprintf(b, `<g class="wf-move" data-from="%s" data-to="%s">`, e.from, e.to)
	fmt.Fprintf(b, `<path d="%s" fill="none" stroke="#57534e" stroke-width="1.3" stroke-linejoin="round" marker-end="url(#wf-arrow-%s)"/>`, path, d.Name)
	if e.label != "" {
		short, anchor := e.label, [...]string{"end", "middle", "start"}[e.side+1]
		if runes := []rune(short); len(runes) > svgLabel {
			short = string(runes[:svgLabel-1]) + "…"
		}
		if e.back && e.from != e.to {
			anchor = "end"
		}
		fmt.Fprintf(b, `<text x="%.1f" y="%.1f" text-anchor="%s" font-size="10.5" fill="#44403c" stroke="#ffffff" stroke-width="3" paint-order="stroke"><title>%s</title>%s</text>`,
			x, y+3, anchor, html.EscapeString(e.label), html.EscapeString(short))
	}
	b.WriteString(`</g>`)
}

// svgWrapText is text in lines of at most width characters, cut between words, and at most 3 lines: the last ends
// in … if there is more
func svgWrapText(text string, width int) []string {
	var lines []string
	line := ""
	for _, word := range strings.Fields(text) {
		if line != "" && len([]rune(line))+1+len([]rune(word)) > width {
			lines, line = append(lines, line), ""
		}
		line = strings.TrimSpace(line + " " + word)
	}
	if lines = append(lines, line); len(lines) > 3 {
		lines = append(lines[:2], lines[2]+"…")
	}
	return lines
}
