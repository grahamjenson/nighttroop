package control_sites_templ

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/grahamjenson/nighttroop/modules/sugarql"
	"nighttroop.t1d.nz/models/controlmodels"
)

// This file lays out the SugarQL page's timeline: where each time is across it, and the rows it has, one for each
// metric the rule reads, one for when the rule was true, and one for each part of the rule.

// The timeline is drawn 1000 wide. Its names are in the gutter on its left, and time runs from there to its right.
const (
	sugarQLWidth      = 1000
	sugarQLGutter     = 190
	sugarQLRight      = 990
	sugarQLMetricRow  = 48
	sugarQLPartRow    = 20
	sugarQLAxisHeight = 22
)

// sugarQLRow is a part of the rule as a row: its number, which the page names it by, and how deep in the rule it is
type sugarQLRow struct {
	N     int
	Depth int
	Part  *sugarql.Part
}

// sugarQLRows are the rule and each part in it, a part before the parts in it, numbered from 1
func sugarQLRows(part *sugarql.Part) []sugarQLRow {
	var rows []sugarQLRow
	var walk func(part *sugarql.Part, depth int)
	walk = func(part *sugarql.Part, depth int) {
		rows = append(rows, sugarQLRow{N: len(rows) + 1, Depth: depth, Part: part})
		for _, each := range part.Parts {
			walk(each, depth+1)
		}
	}
	walk(part, 0)
	return rows
}

// sugarQLX is where a time is across the timeline
func sugarQLX(result *controlmodels.SugarQLResult, at time.Time) float64 {
	whole := result.To.Sub(result.From)
	if whole <= 0 {
		return sugarQLGutter
	}
	share := float64(at.Sub(result.From)) / float64(whole)
	return sugarQLGutter + min(max(share, 0), 1)*(sugarQLRight-sugarQLGutter)
}

// sugarQLY is how far down its row a value is drawn: the highest value of its metric at the top
func sugarQLY(metric controlmodels.SugarQLMetric, value float64) float64 {
	low, high := value, value
	for _, point := range metric.Points {
		low, high = min(low, point.Value), max(high, point.Value)
	}
	if high == low {
		return sugarQLMetricRow / 2
	}
	return 8 + (high-value)/(high-low)*(sugarQLMetricRow-16)
}

// sugarQLUsedBy are the numbers of the parts that read a value, as the page marks the value with
func sugarQLUsedBy(rows []sugarQLRow, value sugarql.Value) string {
	var numbers []string
	for _, row := range rows {
		if slices.Contains(row.Part.Used, value) {
			numbers = append(numbers, strconv.Itoa(row.N))
		}
	}
	return strings.Join(numbers, " ")
}

// sugarQLTicks are the times the timeline's axis names: 6 of them, evenly across it
func sugarQLTicks(result *controlmodels.SugarQLResult) []time.Time {
	var ticks []time.Time
	for n := range 6 {
		ticks = append(ticks, result.From.Add(result.To.Sub(result.From)*time.Duration(n)/5))
	}
	return ticks
}

// sugarQLTime is a time as the page writes it: with its seconds, and with its day when the series is of more than one
func sugarQLTime(result *controlmodels.SugarQLResult, at time.Time) string {
	if result.To.Sub(result.From) > 24*time.Hour || result.From.Day() != result.To.Day() {
		return at.Format("2006-01-02 15:04:05")
	}
	return at.Format("15:04:05")
}

func sugarQLNumber(value float64) string { return strconv.FormatFloat(value, 'f', -1, 64) }

func px(value float64) string { return strconv.FormatFloat(value, 'f', 1, 64) }

// sugarQLHref is the page of a rule asked of a site, with the values of its variables, at the time and of the hours
// the page has now
func sugarQLHref(page *controlmodels.SugarQLPage, example controlmodels.SugarQLExample) string {
	query := url.Values{"rule": {example.Rule}, "hours": {strconv.Itoa(page.Hours)}}
	if !page.AtNow {
		query.Set("at", page.At.Format("2006-01-02T15:04"))
	}
	for name, value := range example.Vars {
		query.Set("var."+name, value)
	}
	return fmt.Sprintf("/sites/%s/sugarql?%s", page.SiteID, query.Encode())
}

// sugarQLAtValue is the time field's value: blank when the rule is asked now
func sugarQLAtValue(page *controlmodels.SugarQLPage) string {
	if page.AtNow {
		return ""
	}
	return page.At.Format("2006-01-02T15:04")
}

// sugarQLMarked is a rule with a mark under the character an issue is at
func sugarQLMarked(rule string, issue controlmodels.SugarQLIssue) string {
	if issue.At < 0 || issue.At > len(rule) {
		return rule
	}
	return rule + "\n" + strings.Repeat(" ", issue.At) + strings.Repeat("^", max(len(issue.Text), 1))
}

// sugarQLTruthFill and sugarQLTruthText are the colours of an answer: green for true, red for false, amber for
// unknown
func sugarQLTruthFill(truth sugarql.Truth) string {
	return map[sugarql.Truth]string{sugarql.True: "fill-green-500", sugarql.False: "fill-red-500", sugarql.Unknown: "fill-amber-400"}[truth]
}

// Where each row of the timeline is, from its top: the axis, then a row for each metric, then the row of when the
// rule was true, then a row for each part
func sugarQLMetricTop(n int) float64 { return sugarQLAxisHeight + float64(n)*sugarQLMetricRow }

func sugarQLTrueTop(result *controlmodels.SugarQLResult) float64 {
	return sugarQLMetricTop(len(result.Metrics)) + 6
}

func sugarQLPartTop(result *controlmodels.SugarQLResult, n int) float64 {
	return sugarQLTrueTop(result) + sugarQLPartRow + 6 + float64(n-1)*sugarQLPartRow
}

func sugarQLHeight(result *controlmodels.SugarQLResult, rows []sugarQLRow) float64 {
	return sugarQLPartTop(result, len(rows)+1) + 4
}

// sugarQLViewBox is the timeline's viewBox
func sugarQLViewBox(result *controlmodels.SugarQLResult, rows []sugarQLRow) string {
	return fmt.Sprintf("0 0 %d %s", sugarQLWidth, px(sugarQLHeight(result, rows)))
}

// sugarQLBand is the width of a band from a time to another, which is at least wide enough to see
func sugarQLBand(result *controlmodels.SugarQLResult, from, to time.Time) float64 {
	return max(sugarQLX(result, to)-sugarQLX(result, from), 3)
}

// sugarQLAnchor is how the name of a time on the axis is set against its line: the last ends at it, so it is not
// cut off at the right of the timeline
func sugarQLAnchor(n int) string {
	if n == 5 {
		return "end"
	}
	return "middle"
}
