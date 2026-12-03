package site_reports_templ

import (
	"context"
	"strings"
	"time"

	"github.com/go-echarts/go-echarts/v2/charts"
	"github.com/go-echarts/go-echarts/v2/opts"
	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/server/components/css"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/display"
	"nighttroop.t1d.nz/utils/i18n"
)

// The Interventions report's colours are the AGP graph's: against a low and against a high the tints it fills below
// and above the range with, the time in range its in range green, and the profile's settings each a colour of its own.
// The alarms and the snoozes are not of a side, so have colours that are not glucose's.
var (
	glucoseLow    = css.Colour("glucose-low")
	glucoseHigh   = css.Colour("glucose-high")
	reportInRange = css.Colour("report-in-range")
	agpTint       = opts.Float(0.5)
	countSeries      = []string{"site.reports.interventions.low", "site.reports.interventions.high", "site.reports.interventions.alarms", "site.reports.interventions.snoozes"}
	countColours     = []string{glucoseLow, glucoseHigh, css.Colour("indigo-500"), css.Colour("slate-400")}
	profileColours   = []string{css.Colour("gray-700"), css.Colour("green-700"), css.Colour("amber-800"), css.Colour("gray-400")}
)

// interventionsChart is a chart of interventions against a low and a high, of alarms and of snoozes (countSeries), a
// bar of each at each of labels, with a tooltip of them all at the one pointed at, and a key that hides any when tapped
func interventionsChart(ctx context.Context, labels []string, names []string, counts ...[]int64) *charts.Bar {
	bars := func(counts []int64) []opts.BarData {
		data := make([]opts.BarData, len(counts))
		for i, count := range counts {
			data[i] = opts.BarData{Name: names[i], Value: count}
		}
		return data
	}
	chart := charts.NewBar()
	chart.SetGlobalOptions(
		charts.WithInitializationOpts(opts.Initialization{Renderer: "svg"}),
		charts.WithAnimation(false),
		charts.WithLegendOpts(opts.Legend{Show: opts.Bool(true), Bottom: "0"}),
		charts.WithTooltipOpts(opts.Tooltip{Show: opts.Bool(true), Trigger: "axis"}),
		charts.WithGridOpts(opts.Grid{Left: "40", Right: "48", Top: "16", Bottom: "56"}),
		charts.WithYAxisOpts(opts.YAxis{Type: "value", Min: 0, MinInterval: 1,
			SplitLine: &opts.SplitLine{Show: opts.Bool(true), LineStyle: &opts.LineStyle{Type: "dashed", Color: gray200}}}),
	)
	chart.SetXAxis(labels)
	for i, series := range countSeries {
		chart.AddSeries(i18n.T(ctx, series), bars(counts[i]), charts.WithItemStyleOpts(opts.ItemStyle{Color: countColours[i], Opacity: agpTint}))
	}
	chart.AddJSFuncs("window.addEventListener('resize', function() { %MY_ECHARTS%.resize(); });")
	return chart
}

// hoursChart is the interventions in each hour of the day, of all the report's days, with what the profile had in
// force through the period's last day as steps: the basal on an axis on the right, and the sensitivity, the carb ratio
// and the low target, each on an axis of its own that is not drawn, shown when its key is tapped
func hoursChart(ctx context.Context, report *sitemodels.Interventions) *charts.Bar {
	var labels, names []string
	var low, high, alarms, snoozes []int64
	settings := make([][]opts.LineData, len(profileSettings))
	for _, hour := range report.Hours {
		label := hourLabel(ctx, int(hour.Hour))
		labels, names = append(labels, label), append(names, label)
		low, high = append(low, hour.Low), append(high, hour.High)
		alarms, snoozes = append(alarms, hour.Alarms), append(snoozes, hour.Snoozes)
		for i, setting := range profileSettings {
			value := opts.LineData{Name: label, Value: "-"}
			if hour.Profile != nil && setting.of(hour.Profile) != nil {
				value.Value = consts.Round(*setting.of(hour.Profile), 2)
			}
			settings[i] = append(settings[i], value)
		}
	}
	chart := interventionsChart(ctx, labels, names, low, high, alarms, snoozes)
	// Room for three rows of keys below it, as a printed sheet is narrow
	chart.GridList[0].Bottom = "104"
	shown := map[string]bool{}
	line := charts.NewLine()
	line.SetXAxis(labels)
	for i, setting := range profileSettings {
		name := i18n.T(ctx, setting.name, i18n.Data{"Units": display.Units(report.Units)})
		shown[name] = i == 0
		axis := opts.YAxis{Type: "value", Show: opts.Bool(i == 0), Position: "right", Min: 0, SplitLine: &opts.SplitLine{Show: opts.Bool(false)}}
		if i == 0 {
			axis.AxisLabel = &opts.AxisLabel{Formatter: "{value} U/hr"}
		}
		chart.ExtendYAxis(axis)
		line.AddSeries(name, settings[i], charts.WithLineChartOpts(opts.LineChart{YAxisIndex: i + 1, Step: "middle", ConnectNulls: opts.Bool(false), ShowSymbol: opts.Bool(false)}),
			charts.WithItemStyleOpts(opts.ItemStyle{Color: profileColours[i]}), charts.WithLineStyleOpts(opts.LineStyle{Color: profileColours[i], Width: 2}))
	}
	chart.Overlap(line)
	chart.SetGlobalOptions(charts.WithLegendOpts(opts.Legend{Show: opts.Bool(true), Bottom: "0", Selected: shown}))
	return chart
}

// profileSettings are what the profile has in force that the hours chart draws, each with its key's message
var profileSettings = []struct {
	name string
	of   func(*sitemodels.ProfileThen) *float64
}{
	{"site.reports.interventions.basal_key", func(p *sitemodels.ProfileThen) *float64 { return p.Basal }},
	{"site.reports.interventions.sensitivity_key", func(p *sitemodels.ProfileThen) *float64 { return p.Sensitivity }},
	{"site.reports.interventions.carb_ratio_key", func(p *sitemodels.ProfileThen) *float64 { return p.CarbRatio }},
	{"site.reports.interventions.target_key", func(p *sitemodels.ProfileThen) *float64 { return p.LowTarget }},
}

// daysChart is the interventions of each day, with the day's time in range as a line on a percent axis on the right.
// With links, tapping a day opens the AGP report of that day, its glucose, as the Interventions report is not of a day.
func daysChart(ctx context.Context, report *sitemodels.Interventions, links bool) *charts.Bar {
	var labels, names, paths []string
	var low, high, alarms, snoozes []int64
	inRange := []opts.LineData{}
	for _, day := range report.Days {
		date, _ := time.Parse(time.DateOnly, day.Date)
		labels, names = append(labels, date.Format("2 Jan")), append(names, date.Format(display.DayLayout))
		paths = append(paths, "'/reports/agp/day-"+day.Date+"'")
		low, high = append(low, day.Low), append(high, day.High)
		alarms, snoozes = append(alarms, day.Alarms), append(snoozes, day.Snoozes)
		percent := opts.LineData{Name: date.Format(display.DayLayout), Value: "-"}
		if day.TimeInRange != nil {
			percent.Value = *day.TimeInRange
		}
		inRange = append(inRange, percent)
	}
	chart := interventionsChart(ctx, labels, names, low, high, alarms, snoozes)
	chart.ExtendYAxis(opts.YAxis{Type: "value", Min: 0, Max: 100, Position: "right", AxisLabel: &opts.AxisLabel{Formatter: "{value}%"},
		SplitLine: &opts.SplitLine{Show: opts.Bool(false)}})
	line := charts.NewLine()
	line.SetXAxis(labels).AddSeries(i18n.T(ctx, "site.reports.interventions.time_in_range"), inRange,
		charts.WithLineChartOpts(opts.LineChart{YAxisIndex: 1, ConnectNulls: opts.Bool(false), ShowSymbol: opts.Bool(true)}),
		charts.WithItemStyleOpts(opts.ItemStyle{Color: reportInRange}), charts.WithLineStyleOpts(opts.LineStyle{Color: reportInRange, Width: 2}))
	chart.Overlap(line)
	if !links {
		return chart
	}
	chart.AddJSFuncs("%MY_ECHARTS%.on('click', function (p) { var paths = [" + strings.Join(paths, ",") + "]; if (paths[p.dataIndex]) { window.location.href = paths[p.dataIndex]; } });")
	return chart
}

// spanText is the lowest and highest of a setting with its unit, one value when they are the same, or a dash
func spanText(ctx context.Context, span *sitemodels.Span, unit string) string {
	switch {
	case span == nil:
		return "–"
	case span.Min == span.Max:
		return display.Value(ctx, &span.Min, unit)
	}
	return display.Value(ctx, &span.Min, "") + "–" + display.Value(ctx, &span.Max, unit)
}

// targetText is the targets the profile had in force, as glucose is written: the low and the high target, one value
// when they are the same, and the lowest and highest of each when they changed
func targetText(low, high *sitemodels.Span, units *consts.Units) string {
	text := func(span *sitemodels.Span) string {
		if span.Min == span.Max {
			return display.GlucoseValue(span.Min, units)
		}
		return display.GlucoseValue(span.Min, units) + "–" + display.GlucoseValue(span.Max, units)
	}
	switch {
	case low == nil && high == nil:
		return "–"
	case low == nil || high == nil || *low == *high:
		return text(cmpOr(low, high)) + " " + display.Units(units)
	}
	return text(low) + " – " + text(high) + " " + display.Units(units)
}

// cmpOr is the first span that is set
func cmpOr(spans ...*sitemodels.Span) *sitemodels.Span {
	for _, span := range spans {
		if span != nil {
			return span
		}
	}
	return nil
}

// placeTitle is a place's hours of the day and the side its interventions were against
func placeTitle(ctx context.Context, place *sitemodels.InterventionPlace) string {
	return i18n.T(ctx, "site.reports.interventions.place_title", i18n.Data{"From": hourLabel(ctx, int(place.From)),
		"To": hourLabel(ctx, int(place.From+place.Hours)), "Kind": i18n.T(ctx, sideWord[place.Against])})
}

// sideWord are the words of a side in a sentence, and other the other side
var (
	sideWord = map[string]string{"low": "site.reports.interventions.low_word", "high": "site.reports.interventions.high_word"}
	other    = map[string]string{"low": "high", "high": "low"}
)

// ofCount is how many of a place's interventions had something
func ofCount(ctx context.Context, some, count int64) string {
	return i18n.T(ctx, "site.reports.interventions.of_count", i18n.Data{"Some": some, "Count": count})
}

// burden is how hard the period was: its interventions, alarms and snoozes in all, and a note of the day that had the
// most of them, "" when no day had one
func burden(ctx context.Context, report *sitemodels.Interventions) (int64, string) {
	var all, most int64
	note := ""
	for _, day := range report.Days {
		count := day.Low + day.High + day.Alarms + day.Snoozes
		if all += count; count > most {
			date, _ := time.Parse(time.DateOnly, day.Date)
			most, note = count, i18n.T(ctx, "site.reports.interventions.most_day", i18n.Data{"Count": count, "Day": date.Format(display.ShortDayLayout)})
		}
	}
	return all, note
}
