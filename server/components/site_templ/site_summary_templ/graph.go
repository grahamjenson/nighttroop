package site_summary_templ

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/go-echarts/go-echarts/v2/charts"
	"github.com/go-echarts/go-echarts/v2/opts"
	"github.com/go-echarts/go-echarts/v2/types"
	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/server/components/css"
	"nighttroop.t1d.nz/server/components/site_templ"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/display"
	"nighttroop.t1d.nz/utils/i18n"
)

const (
	// The glucose axis is from 0 to 16 mmol/L (288 mg/dL) whatever the readings, so every day is drawn alike: a
	// reading above it is drawn past its top, up to overflowShare of the axis more, rather than squashing the rest
	glucoseTopMgdl, overflowShare = 288.0, 0.12
	// The basal's highest rate is drawn at 3 mmol/L (54 mg/dL) up the glucose axis
	basalTopMgdl = 54.0
	// Everything is drawn on one grid, as Carer draws it: glucose on the left axis, the basal on its own axis along
	// the bottom, and the treatments on a hidden axis from 0 at the bottom to 1 at the top
	glucoseAxis, basalAxis, treatmentAxis = 0, 1, 2
	// Carbs are drawn above insulin, near the top of the treatment axis, and a dose's extended part just below its
	// marker, clear of its label
	carbsHeight, insulinHeight, extendedHeight = 0.95, 0.87, 0.83
	// Readings further apart than this are not joined by the glucose line
	glucoseGapMs = 15 * 60_000
)

// ECharts draws with these colours from css/theme.css, as it cannot use the Tailwind classes
var (
	brandNight     = css.Colour("brand-night")
	amber500       = css.Colour("amber-500")
	glucoseLow     = css.Colour("glucose-low")
	glucoseHigh    = css.Colour("glucose-high")
	glucoseInRange = css.Colour("glucose-in-range")
	blue500        = css.Colour("blue-500")
	blue700        = css.Colour("blue-700")
	gray200        = css.Colour("gray-200")
	gray700        = css.Colour("gray-700")
)

// pointingDown and pointingUp are the legend's triangles, insulin's and carbs', the same size as each other
const (
	pointingDown = "path://M0,0L2,0L1,2Z"
	pointingUp   = "path://M1,0L2,2L0,2Z"
)

// legend is the graph's key, each drawn as it is on the graph: a legend draws its series' symbol unturned, so insulin's
// triangles, turned to point down, would point up, and the basal, a line without symbols over a shaded area, would be
// a line through a circle. Each is named as its series is, so clicking it hides that series.
func legend(ctx context.Context) []map[string]any {
	return []map[string]any{
		{"name": i18n.T(ctx, "site.summary.graph.insulin"), "icon": pointingDown},
		{"name": "SMB", "icon": pointingDown},
		{"name": i18n.T(ctx, "site.summary.graph.carbs"), "icon": pointingUp},
		{"name": i18n.T(ctx, "site.summary.graph.basal"), "icon": "rect", "itemStyle": map[string]any{"color": "transparent", "borderColor": brandNight, "borderWidth": 2}},
		{"name": i18n.T(ctx, "site.summary.graph.target"), "icon": "path://M0,4L12,4L12,6L0,6Z", "itemStyle": map[string]any{"color": blue700}},
	}
}

// isSMB is whether a dose is a loop's small automatic bolus, which is drawn smaller and fainter than one given by hand:
// Trio's and iAPS's are sent as SMB, and Loop's as a bolus that is automatic
func isSMB(d *sitemodels.SiteInsulinDose) bool {
	return (d.DoseType != nil && strings.EqualFold(*d.DoseType, "SMB")) || (d.Automatic != nil && *d.Automatic)
}

// extendedMinutes are the minutes a combo or extended bolus's extended dose is given over, or 0 when it has none, or
// none over time, as an extended dose with no duration is given at once, as doseText reads it
func extendedMinutes(d *sitemodels.SiteInsulinDose) int64 {
	if d.ExtendedDose == nil || *d.ExtendedDose <= 0 || d.ExtendedDurationMinutes == nil || *d.ExtendedDurationMinutes <= 0 {
		return 0
	}
	return *d.ExtendedDurationMinutes
}

// graph is the summary as a go-echarts chart on one grid, as Carer draws it: the urgent range and the range shaded
// across it, the targets in force each minute as bands over those, the glucose as dots joined by a thin line, the basal
// in force each minute along the bottom, and above the readings carbs as triangles pointing up and insulin as
// triangles pointing down, a loop's SMBs smaller and fainter. Treatments are added newest first, as the searches give
// them: where labels of treatments close together overlap, ECharts keeps the first, so the latest can be read.
//
// ECharts shows times in the browser's timezone, or in UTC, so each time is moved by the location's offset
// from UTC at that time, and drawn in UTC: the axis and tooltips then show the location's time.
func graph(ctx context.Context, s *sitemodels.Summary, now int64, location *time.Location) *charts.Scatter {
	at := inLocation(location)
	// The glucose axis ends on a whole number, 16 or 288, so its labels are round
	glucoseTop, basalMax := math.Round(s.Units.FromMGDL(glucoseTopMgdl)), highestBasal(s)
	chart := newGraphChart(ctx, s, now, at, glucoseTop, basalMax)

	// Readings are red below the range, amber above and the brand colour in it, with its bounds as dashed lines; behind
	// them the urgent range and the range are shaded across the graph, and each stretch of the same targets over them
	lows, highs, inRange, glucoseLine := glucosePoints(s, at, glucoseTop)
	bands, targetLines := targets(s, now, at)
	dot := charts.WithScatterChartOpts(opts.ScatterChart{SymbolSize: 6})
	low, high := i18n.T(ctx, "site.summary.graph.low"), i18n.T(ctx, "site.summary.graph.high")
	chart.AddSeries(low, lows, seriesID("low"), dot, charts.WithItemStyleOpts(opts.ItemStyle{Color: glucoseLow}), dashed(glucoseLow), charts.WithMarkLineNameYAxisItemOpts(opts.MarkLineNameYAxisItem{Name: low, YAxis: s.RangeLow}))
	chart.AddSeries(high, highs, seriesID("high"), dot, charts.WithItemStyleOpts(opts.ItemStyle{Color: glucoseHigh}), dashed(glucoseHigh), charts.WithMarkLineNameYAxisItemOpts(opts.MarkLineNameYAxisItem{Name: high, YAxis: s.RangeHigh}))
	chart.AddSeries(i18n.T(ctx, "site.summary.graph.in_range"), inRange, append(bands, seriesID("in-range"), dot, charts.WithItemStyleOpts(opts.ItemStyle{Color: glucoseInRange}))...)

	insulin, smbs, carbs := treatmentPoints(ctx, s, at)
	chart.AddSeries("SMB", smbs, marker(brandNight, 7, true)...)
	chart.AddSeries(i18n.T(ctx, "site.summary.graph.insulin"), insulin, append(marker(brandNight, 10, false), seriesID("insulin"))...)
	// A label that would pass the graph's right edge, as the long one of a combo bolus given just now would, is drawn
	// left of its marker instead
	chart.AddJSFuncStrs("%MY_ECHARTS%.setOption({series: [{id: 'insulin', labelLayout: function (p) { return p.labelRect.x + p.labelRect.width <= %MY_ECHARTS%.getWidth() ? {hideOverlap: true} : {hideOverlap: true, x: p.rect.x - 5, y: p.rect.y + p.rect.height / 2, align: 'right', verticalAlign: 'middle'}; }}]});")
	chart.AddSeries(i18n.T(ctx, "site.summary.graph.carbs"), carbs, marker(amber500, 10, false)...)

	lines := charts.NewLine()
	// A dose's extended part is a faint line below its marker over the time it is given, named as insulin is, so the
	// legend's Insulin hides both
	lines.AddSeries(i18n.T(ctx, "site.summary.graph.insulin"), extendedParts(s, at),
		charts.WithLineChartOpts(opts.LineChart{YAxisIndex: treatmentAxis, ShowSymbol: opts.Bool(false), ConnectNulls: opts.Bool(false)}),
		charts.WithLineStyleOpts(opts.LineStyle{Color: brandNight, Width: 3, Opacity: opts.Float(0.5)}),
	)
	lines.AddSeries(i18n.T(ctx, "site.summary.graph.target"), targetLines,
		charts.WithLineChartOpts(opts.LineChart{ShowSymbol: opts.Bool(false), ConnectNulls: opts.Bool(false)}),
		charts.WithLineStyleOpts(opts.LineStyle{Color: blue700, Width: 1.5}),
		charts.WithItemStyleOpts(opts.ItemStyle{Color: blue700}),
	)
	lines.AddSeries(i18n.T(ctx, "site.summary.graph.glucose"), glucoseLine, seriesID("glucose"),
		charts.WithLineChartOpts(opts.LineChart{ShowSymbol: opts.Bool(false), ConnectNulls: opts.Bool(false)}),
		charts.WithLineStyleOpts(opts.LineStyle{Color: brandNight, Width: 1, Opacity: opts.Float(0.3)}),
	)
	basals := basalSteps(s, now, at)
	lines.AddSeries(i18n.T(ctx, "site.summary.graph.basal"), basals, basalOpts(ctx, basals, basalMax)...)
	chart.Overlap(lines)
	chart.AddJSFuncs("window.addEventListener('resize', function() { %MY_ECHARTS%.resize(); });")
	// Pointing at the alarm bar, which is under the grid, shows the graph's tooltip of that time, as pointing at the
	// graph above it does. A span is drawn at least 3 pixels wide, so the pointer is taken to be within the span's own
	// time, at its middle when that is narrower than a pixel: the tooltip is of a time in the span, as of a snooze
	// made just now.
	chart.AddJSFuncStrs("(function () { var bar = document.getElementById('site--summary--alarm-bar'); if (!bar) return; " +
		"function px(t) { return %MY_ECHARTS%.convertToPixel({xAxisIndex: 0}, +t); } " +
		"bar.addEventListener('mousemove', function (e) { var box = %MY_ECHARTS%.getDom().getBoundingClientRect(), x = e.clientX - box.left, span = e.target.dataset; " +
		"if (span.from) { var from = px(span.from), to = px(span.to); x = to - from < 1 ? (from + to) / 2 : Math.min(Math.max(x, from), to); } " +
		"%MY_ECHARTS%.dispatchAction({type: 'showTip', x: x, y: box.height / 2}); }); " +
		"bar.addEventListener('mouseleave', function () { %MY_ECHARTS%.dispatchAction({type: 'hideTip'}); }); })();")
	return chart
}

// localTime is a time in milliseconds moved by its location's offset from UTC then, so drawn in UTC it shows the
// location's time
type localTime func(ms int64) int64

// inLocation is each time as location's
func inLocation(location *time.Location) localTime {
	return func(ms int64) int64 {
		_, offset := time.UnixMilli(ms).In(location).Zone()
		return ms + int64(offset)*1000
	}
}

// highestBasal is the summary's highest basal rate, at least 1 U/hr, which the basal's axis is scaled to
func highestBasal(s *sitemodels.Summary) float64 {
	basalMax := 1.0
	for _, m := range s.Minutes {
		if m.Basal != nil {
			basalMax = max(basalMax, *m.Basal)
		}
	}
	return basalMax
}

// newGraphChart is the graph's chart with its axes, tooltip, grid and legend, from the summary's start to now, and
// no series yet
func newGraphChart(ctx context.Context, s *sitemodels.Summary, now int64, at localTime, glucoseTop, basalMax float64) *charts.Scatter {
	basalTop := math.Round(s.Units.FromMGDL(basalTopMgdl))
	since, until := at(s.Since), at(now)

	chart := charts.NewScatter()
	chart.SetGlobalOptions(
		charts.WithInitializationOpts(opts.Initialization{Renderer: "svg"}),
		charts.WithAnimation(false),
		charts.WithLegendOpts(opts.Legend{Show: opts.Bool(true), Bottom: "0", Data: legend(ctx)}),
		// Pointing at a time shows the glucose, basal, target and treatments then
		charts.WithTooltipOpts(opts.Tooltip{Show: opts.Bool(true), Trigger: "axis", AxisPointer: &opts.AxisPointer{Type: "line", Snap: opts.Bool(false)},
			Formatter: opts.FuncOpts(hoverTooltip(ctx, s, now, at))}),
		// Wide enough on the right for the label of a dose or meal given just now, which is drawn right of its marker,
		// and the basal's highest rate; tall enough at the top for readings drawn past the axis, and at the bottom for
		// the times and the legend
		charts.WithGridOpts(opts.Grid{Left: "60", Right: "70", Top: "40", Bottom: "66"}),
		charts.WithXAxisOpts(opts.XAxis{
			Type: "time", Min: since, Max: until,
			// The first and last labels would be the exact times the summary covers, down to the millisecond
			AxisLabel: &opts.AxisLabel{ShowMinLabel: opts.Bool(false), ShowMaxLabel: opts.Bool(false)},
			SplitLine: &opts.SplitLine{Show: opts.Bool(true), LineStyle: &opts.LineStyle{Type: "dashed", Color: gray200}},
		}),
		charts.WithYAxisOpts(opts.YAxis{Type: "value", Min: 0, Max: glucoseTop, SplitLine: &opts.SplitLine{Show: opts.Bool(false)}}),
	)
	// go-echarts has no series' clip or axis interval, so here the glucose is let past the axis's top, and the axis is
	// marked in quarters, 0, 4, 8, 12 and 16 mmol/L, so its top is marked and none is crowded beside it.
	// The legend's items are apart on a wide graph, and closer on a phone, where they take two lines.
	// On a phone the times are fewer, so they are not drawn over each other, and the bottom is taller, as the legend
	// takes two lines there; a wider graph has the grid's margins above. A day's midnight is marked with its month, as
	// "16 Nov", not alone as "16", which reads as the glucose axis's 16
	chart.AddJSFuncStrs(types.FuncStr(fmt.Sprintf("%%MY_ECHARTS%%.setOption({useUTC: true, xAxis: [{axisLabel: {formatter: {day: '{d} {MMM}'}}}], yAxis: [{interval: %g}], series: [{id: 'low', clip: false}, {id: 'high', clip: false}, {id: 'in-range', clip: false}, {id: 'glucose', clip: false}], "+
		"media: [{option: {legend: {itemGap: 24}, grid: {left: 60, bottom: 66}, xAxis: [{splitNumber: 5}]}}, {query: {maxWidth: 500}, option: {legend: {itemGap: 10}, grid: {left: 40, bottom: 90}, xAxis: [{splitNumber: 3}]}}]});", glucoseTop/4)))
	chart.ExtendYAxis(
		// The basal's highest rate reaches basalTop up the glucose axis
		opts.YAxis{Type: "value", Min: 0, Max: basalMax * glucoseTop / basalTop, Show: opts.Bool(false)},
		opts.YAxis{Type: "value", Min: 0, Max: 1, Show: opts.Bool(false)},
	)
	return chart
}

// glucosePoints are the readings as dots below, above and in the range, and the line joining them, broken where they
// are more than glucoseGapMs apart. A reading above the axis is drawn past its top, but no further than overflowShare
// of it, so it stays on the page.
func glucosePoints(s *sitemodels.Summary, at localTime, glucoseTop float64) (lows, highs, inRange []opts.ScatterData, line []opts.LineData) {
	drawn := func(reading float64) float64 { return min(reading, glucoseTop*(1+overflowShare)) }
	for i, r := range s.GlucoseReadings {
		point := opts.ScatterData{Value: []any{at(r.OccurredAt), drawn(r.Reading)}}
		switch display.GlucoseRange(r.Reading, s.RangeLow, s.RangeHigh) {
		case "Low":
			lows = append(lows, point)
		case "High":
			highs = append(highs, point)
		default:
			inRange = append(inRange, point)
		}
		if i > 0 && s.GlucoseReadings[i-1].OccurredAt-r.OccurredAt > glucoseGapMs {
			line = append(line, opts.LineData{Value: "-"})
		}
		line = append(line, opts.LineData{Value: []any{at(r.OccurredAt), drawn(r.Reading)}})
	}
	return lows, highs, inRange, line
}

// targets are the bands shaded behind the readings, the urgent range and the range across the graph and over them the
// targets in force, with the lines of the low and high target. The targets in force are a light band, edged by darker
// lines of the low and high target, each a step as it changes, broken where there is none.
func targets(s *sitemodels.Summary, now int64, at localTime) (bands []charts.SeriesOpts, targetLines []opts.LineData) {
	since, until := at(s.Since), at(now)
	bands = []charts.SeriesOpts{
		charts.WithMarkAreaStyleOpts(opts.MarkAreaStyle{Label: &opts.Label{Show: opts.Bool(false)}}),
		band(since, until, s.RangeUrgentHigh, s.RangeUrgentLow, brandNight, 0.02),
		band(since, until, s.RangeHigh, s.RangeLow, brandNight, 0.04),
	}
	var highLine []opts.LineData
	for _, r := range runs(s, now, func(m sitemodels.SummaryMinute) []*float64 { return []*float64{m.LowTarget, m.HighTarget} }) {
		if r.values[0] == nil || r.values[1] == nil {
			targetLines, highLine = append(targetLines, opts.LineData{Value: "-"}), append(highLine, opts.LineData{Value: "-"})
			continue
		}
		bands = append(bands, band(at(r.start), at(r.end), *r.values[1], *r.values[0], blue500, 0.1))
		targetLines = append(targetLines, opts.LineData{Value: []any{at(r.start), *r.values[0]}}, opts.LineData{Value: []any{at(r.end), *r.values[0]}})
		highLine = append(highLine, opts.LineData{Value: []any{at(r.start), *r.values[1]}}, opts.LineData{Value: []any{at(r.end), *r.values[1]}})
	}
	return bands, append(append(targetLines, opts.LineData{Value: "-"}), highLine...)
}

// band is a shaded area behind the readings from start to end and from high to low
func band(start, end int64, high, low float64, colour string, opacity float32) charts.SeriesOpts {
	return charts.WithMarkAreaNameCoordItemOpts(opts.MarkAreaNameCoordItem{Coordinate0: []any{start, high}, Coordinate1: []any{end, low}, ItemStyle: &opts.ItemStyle{Color: colour, Opacity: opts.Float(opacity)}})
}

// dashed draws a series' mark lines as thin dashed lines of colour, without labels
func dashed(colour string) charts.SeriesOpts {
	return charts.WithMarkLineStyleOpts(opts.MarkLineStyle{Symbol: []string{"none", "none"}, Label: &opts.Label{Show: opts.Bool(false)}, LineStyle: &opts.LineStyle{Type: "dashed", Color: colour, Width: 1}})
}

// seriesID gives a series the ID the chart's script sets its options by
func seriesID(id string) charts.SeriesOpts {
	return charts.WithSeriesOpts(func(s *charts.SingleSeries) { s.Id = id })
}

// marker is a row of treatments on the treatment axis, labelled with what they were unless faint, as SMBs are
// given every few minutes
func marker(colour string, size int, faint bool) []charts.SeriesOpts {
	opacity := float32(1)
	if faint {
		opacity = 0.5
	}
	return []charts.SeriesOpts{
		charts.WithScatterChartOpts(opts.ScatterChart{YAxisIndex: treatmentAxis, Symbol: "triangle", SymbolSize: size}),
		charts.WithItemStyleOpts(opts.ItemStyle{Color: colour, Opacity: opts.Float(opacity)}),
		charts.WithLabelOpts(opts.Label{Show: opts.Bool(!faint), Position: "right", Formatter: "{b}", Color: gray700}),
		// Treatments a moment apart would have their labels written over each other
		charts.WithLabelLayoutOpts(opts.LabelLayout{HideOverlap: opts.Bool(true)}),
	}
}

// treatmentPoints are the insulin doses given by hand, a loop's SMBs and the carbs, each labelled with how much
func treatmentPoints(ctx context.Context, s *sitemodels.Summary, at localTime) (insulin, smbs, carbs []opts.ScatterData) {
	for _, d := range s.InsulinDoses {
		point := opts.ScatterData{Name: doseText(ctx, d, "U"), Value: []any{at(d.OccurredAt), insulinHeight}, SymbolRotate: 180}
		if isSMB(d) {
			smbs = append(smbs, point)
		} else {
			insulin = append(insulin, point)
		}
	}
	for _, f := range s.FoodIntakes {
		if f.Carbs != nil {
			carbs = append(carbs, opts.ScatterData{Name: display.Value(ctx, f.Carbs, "g"), Value: []any{at(f.OccurredAt), carbsHeight}})
		}
	}
	return insulin, smbs, carbs
}

// extendedParts are the lines of each dose's extended part, just below its marker, from when it was given until its
// extended dose is all given, each broken from the next
func extendedParts(s *sitemodels.Summary, at localTime) []opts.LineData {
	var parts []opts.LineData
	for _, d := range s.InsulinDoses {
		if minutes := extendedMinutes(d); minutes > 0 {
			parts = append(parts, opts.LineData{Value: []any{at(d.OccurredAt), extendedHeight}},
				opts.LineData{Value: []any{at(d.OccurredAt + minutes*60_000), extendedHeight}}, opts.LineData{Value: "-"})
		}
	}
	return parts
}

// basalSteps is the basal's line: it steps to each rate when it comes into force, and falls to nothing where none is
// in force
func basalSteps(s *sitemodels.Summary, now int64, at localTime) []opts.LineData {
	var basals []opts.LineData
	var last *float64
	for _, r := range runs(s, now, func(m sitemodels.SummaryMinute) []*float64 { return []*float64{m.Basal} }) {
		rate := r.values[0]
		switch {
		case rate != nil && last == nil:
			basals = append(basals, opts.LineData{Value: []any{at(r.start), 0}}, opts.LineData{Value: []any{at(r.start), *rate}}, opts.LineData{Value: []any{at(r.end), *rate}})
		case rate != nil:
			basals = append(basals, opts.LineData{Value: []any{at(r.start), *rate}}, opts.LineData{Value: []any{at(r.end), *rate}})
		case last != nil:
			basals = append(basals, opts.LineData{Value: []any{at(r.start), 0}})
		}
		last = rate
	}
	if last != nil {
		basals = append(basals, opts.LineData{Value: []any{at(now), 0}})
	}
	return basals
}

// basalOpts draw the basal along the bottom on its own axis, shaded beneath. Its highest rate, if any is in force, is
// labelled on the right, where Carer labels it, by a mark line not drawn so it is not read as glucose.
func basalOpts(ctx context.Context, basals []opts.LineData, basalMax float64) []charts.SeriesOpts {
	basal := []charts.SeriesOpts{
		charts.WithLineChartOpts(opts.LineChart{YAxisIndex: basalAxis, ShowSymbol: opts.Bool(false)}),
		charts.WithLineStyleOpts(opts.LineStyle{Color: brandNight, Width: 2}),
		charts.WithItemStyleOpts(opts.ItemStyle{Color: brandNight}),
		charts.WithAreaStyleOpts(opts.AreaStyle{Color: brandNight, Opacity: opts.Float(0.1)}),
	}
	if len(basals) > 0 {
		basal = append(basal,
			charts.WithMarkLineStyleOpts(opts.MarkLineStyle{Symbol: []string{"none", "none"}, Label: &opts.Label{Show: opts.Bool(true), Position: "end", Formatter: "{c} U/hr", Color: gray700}, LineStyle: &opts.LineStyle{Color: "transparent"}}),
			charts.WithMarkLineNameYAxisItemOpts(opts.MarkLineNameYAxisItem{Name: i18n.T(ctx, "site.summary.graph.highest_basal"), YAxis: consts.Round(basalMax, 2)}),
		)
	}
	return basal
}

// run is a stretch of minutes from start to end with the same values
type run struct {
	start, end int64
	values     []*float64
}

// runs are the summary's minutes up to now joined into stretches whose values are the same
func runs(s *sitemodels.Summary, now int64, values func(sitemodels.SummaryMinute) []*float64) []run {
	var all []run
	for i, m := range s.Minutes {
		start := s.Since + int64(i)*60_000
		if start >= now {
			break
		}
		end := min(start+60_000, now)
		v := values(m)
		if len(all) > 0 && slices.EqualFunc(all[len(all)-1].values, v, func(a, b *float64) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }) {
			all[len(all)-1].end = end
			continue
		}
		all = append(all, run{start: start, end: end, values: v})
	}
	return all
}

// alarmSpan is a time the alarm bar shows one alarm for, from and until, in milliseconds
type alarmSpan struct {
	Type     string
	Enabled  bool
	From, To int64
	// Snoozed is whether the identity had the alarm snoozed then
	Snoozed bool
}

// alarmBar is the one alarm the bar shows at each time a condition was true, the oldest first: the most important
// whose condition was true then. An alarm that is on is before one that is off, as it was active and the other only
// would have been, and then they are as given, which is as alarms.Types lists them, the most urgent first. So a part
// an alarm was quiet for is never on the bar: the louder alarm that quieted it is on and before it. A part an alarm
// was snoozed for is on the bar, as a span of its own that says so.
func alarmBar(kinds []sitemodels.SummaryAlarmPeriods) []alarmSpan {
	var ranked []sitemodels.SummaryAlarmPeriods
	for _, on := range []bool{true, false} {
		for _, kind := range kinds {
			if kind.Enabled == on {
				ranked = append(ranked, kind)
			}
		}
	}
	// Between two times next to each other at which any period starts or ends, the alarms whose condition is true
	// are the same
	var cuts []int64
	for _, kind := range kinds {
		for _, period := range kind.Periods {
			cuts = append(cuts, period.From, period.To)
			for _, part := range period.Snoozed {
				cuts = append(cuts, part.From, part.To)
			}
		}
	}
	slices.Sort(cuts)
	cuts = slices.Compact(cuts)
	var bar []alarmSpan
	for i := 1; i < len(cuts); i++ {
		from, to := cuts[i-1], cuts[i]
		// snoozed is last set of the period found, which is the alarm's then
		snoozed := false
		at := slices.IndexFunc(ranked, func(kind sitemodels.SummaryAlarmPeriods) bool {
			return slices.ContainsFunc(kind.Periods, func(p sitemodels.SummaryAlarmPeriod) bool {
				snoozed = slices.ContainsFunc(p.Snoozed, func(s sitemodels.SummaryAlarmSnooze) bool { return s.From <= from && to <= s.To })
				return p.From <= from && to <= p.To
			})
		})
		if at < 0 {
			continue
		}
		if last := len(bar) - 1; last >= 0 && bar[last].Type == ranked[at].Type && bar[last].To == from && bar[last].Snoozed == snoozed {
			bar[last].To = to
			continue
		}
		bar = append(bar, alarmSpan{Type: ranked[at].Type, Enabled: ranked[at].Enabled, From: from, To: to, Snoozed: snoozed})
	}
	return bar
}

// alarmColours are each alarm's colour on the bar and in the tooltip, solid when it is on and outlined over a light fill
// when it is off: the lows red and the highs amber, as the graph's readings are, a fast change blue, no data grey and
// the device battery the brand's night
var alarmColours = map[string][2]string{
	"urgent_low":     {"bg-glucose-very-low", "border border-glucose-very-low bg-glucose-very-low/20"},
	"low":            {"bg-glucose-low", "border border-glucose-low bg-glucose-low/20"},
	"predicted_low":  {"bg-rose-400", "border border-rose-400 bg-rose-400/20"},
	"urgent_high":    {"bg-glucose-very-high", "border border-glucose-very-high bg-glucose-very-high/20"},
	"high":           {"bg-glucose-high", "border border-glucose-high bg-glucose-high/20"},
	"fast_rise":      {"bg-blue-700", "border border-blue-700 bg-blue-700/20"},
	"fast_drop":      {"bg-blue-500", "border border-blue-500 bg-blue-500/20"},
	"no_data":        {"bg-gray-500", "border border-gray-500 bg-gray-500/20"},
	"device_battery": {"bg-brand-night", "border border-brand-night bg-brand-night/20"},
}

// alarmClass is an alarm's colour, as it is on or off
func alarmClass(kind string, enabled bool) string {
	if enabled {
		return alarmColours[kind][0]
	}
	return alarmColours[kind][1]
}

// snoozedClass makes an alarm's colour lighter where it was snoozed, on the bar as in the tooltip
func snoozedClass(snoozed bool) string {
	if snoozed {
		return "opacity-50"
	}
	return ""
}

// alarmLabel is an alarm's name, as the alarm banner names it, which says so when the alarm is off
func alarmLabel(ctx context.Context, kind string, enabled bool) string {
	if enabled {
		return site_templ.AlarmName(ctx, kind)
	}
	return i18n.T(ctx, "site.summary.alarm_bar.off", i18n.Data{"AlarmName": site_templ.AlarmName(ctx, kind)})
}

// alarmSpanStyle is where a span is across the bar, which is the graph's time axis: from the summary's start to now,
// in the location's time as the graph draws it. One that starts at the bar's end is moved into it, so it shows.
func alarmSpanStyle(s *sitemodels.Summary, span alarmSpan, now int64, at localTime) string {
	whole := float64(at(now) - at(s.Since))
	share := func(ms int64) float64 { return min(max(float64(at(ms)-at(s.Since))/whole, 0), 1) * 100 }
	return fmt.Sprintf("left: min(%.2f%%, calc(100%% - 3px)); width: %.2f%%", share(span.From), share(span.To)-share(span.From))
}

// hover is what the tooltip looks up for the time pointed at, in the location's time as the graph draws it: each
// reading, each stretch of a basal and of targets, and each treatment, with their values written as the tables write
// them, and the text of its lines, whose {names} it fills in
type hover struct {
	Units      string            `json:"units"`
	Readings   [][]any           `json:"readings"`
	Basal      [][]any           `json:"basal"`
	Target     [][]any           `json:"target"`
	Treatments [][]any           `json:"treatments"`
	// Alarms are each period of each alarm, the most important alarm first: its start and end, its name, how long it
	// was, the classes of its colour on the bar, the parts of it the alarm was quiet for, each its start, its end
	// and the name of the louder alarm that was active then, and the parts it was snoozed for, each its start and end
	Alarms [][]any           `json:"alarms"`
	Text       map[string]string `json:"text"`
}

// hoverTooltip is the tooltip shown pointing at a time, each alarm whose condition was true then with how long it
// was last: the time, the reading nearest it within 5 minutes and when it
// was, the basal and the targets in force then, and any treatment within 5 minutes
func hoverTooltip(ctx context.Context, s *sitemodels.Summary, now int64, at localTime) string {
	h := hover{Units: display.Units(s.Units), Readings: [][]any{}, Basal: [][]any{}, Target: [][]any{}, Treatments: [][]any{}, Alarms: [][]any{}, Text: map[string]string{
		"noReading": i18n.T(ctx, "site.summary.graph.tooltip.no_reading"),
		"reading":   i18n.T(ctx, "site.summary.graph.tooltip.reading", i18n.Data{"Reading": "{reading}", "Units": "{units}", "Time": "{time}"}),
		"basal":     i18n.T(ctx, "site.summary.graph.tooltip.basal", i18n.Data{"Basal": "{basal}"}),
		"target":    i18n.T(ctx, "site.summary.graph.tooltip.target", i18n.Data{"Target": "{target}", "Units": "{units}"}),
		"treatment": i18n.T(ctx, "site.summary.graph.tooltip.treatment", i18n.Data{"Treatment": "{treatment}", "Time": "{time}"}),
		"alarm":     i18n.T(ctx, "site.summary.graph.tooltip.alarm", i18n.Data{"AlarmName": "{alarm}", "Duration": "{duration}", "From": "{from}", "To": "{to}"}),
		"quiet":     i18n.T(ctx, "site.summary.graph.tooltip.alarm_quiet", i18n.Data{"From": "{quietFrom}", "To": "{quietTo}", "Louder": "{louder}"}),
		"snoozed":   i18n.T(ctx, "site.summary.graph.tooltip.alarm_snoozed", i18n.Data{"From": "{snoozedFrom}", "To": "{snoozedTo}"}),
	}}
	for _, r := range s.GlucoseReadings {
		h.Readings = append(h.Readings, []any{at(r.OccurredAt), display.Glucose(ctx, r.Reading, s.Units)})
	}
	for _, r := range runs(s, now, func(m sitemodels.SummaryMinute) []*float64 { return []*float64{m.Basal} }) {
		if r.values[0] != nil {
			h.Basal = append(h.Basal, []any{at(r.start), at(r.end), display.Value(ctx, r.values[0], "")})
		}
	}
	for _, r := range runs(s, now, func(m sitemodels.SummaryMinute) []*float64 { return []*float64{m.LowTarget, m.HighTarget} }) {
		if r.values[0] != nil && r.values[1] != nil {
			h.Target = append(h.Target, []any{at(r.start), at(r.end), display.Glucose(ctx, *r.values[0], s.Units) + "–" + display.Glucose(ctx, *r.values[1], s.Units)})
		}
	}
	for _, d := range s.InsulinDoses {
		what := "site.summary.graph.tooltip.insulin"
		if isSMB(d) {
			what = "site.summary.graph.tooltip.smb"
		}
		dose := i18n.Data{"Dose": doseText(ctx, d, "U")}
		h.Treatments = append(h.Treatments, []any{at(d.OccurredAt), i18n.T(ctx, what, dose)})
	}
	for _, f := range s.FoodIntakes {
		if f.Carbs != nil {
			h.Treatments = append(h.Treatments, []any{at(f.OccurredAt), i18n.T(ctx, "site.summary.graph.tooltip.carbs", i18n.Data{"Carbs": display.Value(ctx, f.Carbs, "g")})})
		}
	}
	for _, alarm := range s.AlarmPeriods {
		for _, p := range alarm.Periods {
			quiet := [][]any{}
			for _, part := range p.Quiet {
				quiet = append(quiet, []any{at(part.From), at(part.To), site_templ.AlarmName(ctx, part.By)})
			}
			snoozed := [][]any{}
			for _, part := range p.Snoozed {
				snoozed = append(snoozed, []any{at(part.From), at(part.To)})
			}
			h.Alarms = append(h.Alarms, []any{at(p.From), at(p.To), alarmLabel(ctx, alarm.Type, alarm.Enabled), display.Duration(ctx, p.To-p.From), alarmClass(alarm.Type, alarm.Enabled), quiet, snoozed})
		}
	}
	data, _ := json.Marshal(h)
	// go-echarts writes a function into the page as it is, but leaves a double quote in it escaped, so the data is
	// written with single quotes; its strings are numbers, units and text written here, a quote in which is made
	// typographic, as go-echarts doubles a backslash escaping it
	return fmt.Sprintf(hoverScript, strings.NewReplacer(`\"`, "”", `'`, "’", `"`, `'`).Replace(string(data)))
}

// hoverScript makes the tooltip's formatter, with the data it looks up made once, not on each move of the pointer. At a
// time a louder alarm quieted an alarm, or the alarm was snoozed, the alarm's colour is lighter and its line says from
// when until when. It has no comment of its own, as go-echarts writes it on one line.
const hoverScript = `(function () {
	var d = %s, near = 5 * 60000, quote = String.fromCharCode(34);
	function time(t) { return new Date(t).toISOString().slice(11, 16); }
	function fill(text, values) {
		for (var name in values) text = text.split('{' + name + '}').join(values[name]);
		return text;
	}
	function during(runs, t) {
		for (var i = 0; i < runs.length; i++) {
			if (runs[i][0] <= t && t < runs[i][1]) return runs[i][2];
		}
		return null;
	}
	return function (p) {
		var t = (Array.isArray(p) ? p[0] : p).axisValue;
		var lines = ['<b>' + new Date(t).toISOString().slice(0, 16).replace('T', ' ') + '</b>'];
		var reading = null;
		d.readings.forEach(function (r) {
			if (Math.abs(r[0] - t) <= near && (reading === null || Math.abs(r[0] - t) < Math.abs(reading[0] - t))) reading = r;
		});
		lines.push(reading === null ? d.text.noReading : fill(d.text.reading, {reading: reading[1], units: d.units, time: time(reading[0])}));
		var basal = during(d.basal, t), target = during(d.target, t);
		if (basal !== null) lines.push(fill(d.text.basal, {basal: basal}));
		if (target !== null) lines.push(fill(d.text.target, {target: target, units: d.units}));
		d.treatments.forEach(function (x) {
			if (Math.abs(x[0] - t) <= near) lines.push(fill(d.text.treatment, {treatment: x[1], time: time(x[0])}));
		});
		d.alarms.forEach(function (a) {
			if (t < a[0] || a[1] < t) return;
			function part(q) { return q[0] <= t && t <= q[1]; }
			var quiet = a[5].filter(part)[0], snoozed = a[6].filter(part)[0];
			lines.push('<span class=' + quote + 'mr-1 inline-block h-2 w-3 rounded-sm ' + a[4] + (quiet || snoozed ? ' opacity-50' : '') + quote + '></span>' +
				fill(d.text.alarm, {alarm: a[2], duration: a[3], from: time(a[0]), to: time(a[1])}) +
				(quiet ? fill(d.text.quiet, {quietFrom: time(quiet[0]), quietTo: time(quiet[1]), louder: quiet[2]}) : '') +
				(snoozed ? fill(d.text.snoozed, {snoozedFrom: time(snoozed[0]), snoozedTo: time(snoozed[1])}) : ''));
		});
		return lines.join('<br/>');
	};
})()`
