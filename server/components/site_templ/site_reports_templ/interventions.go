package site_reports_templ

import (
	"context"
	"strings"
	"time"

	"github.com/go-echarts/go-echarts/v2/charts"
	"github.com/go-echarts/go-echarts/v2/opts"
	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/server/components/css"
	"nighttroop.t1d.nz/utils/display"
	"nighttroop.t1d.nz/utils/i18n"
)

// The Interventions report's charts have the AGP report's colours: against a low as its low, against a high as its
// high, and the time in range as its in range
var (
	glucoseLow     = css.Colour("glucose-low")
	glucoseHigh    = css.Colour("glucose-high")
	glucoseInRange = css.Colour("glucose-in-range")
)

// interventionsChart is a chart of interventions against a low and a high, a pair of bars at each of labels, with a
// tooltip of both at the one pointed at, and a key that hides either when tapped
func interventionsChart(ctx context.Context, labels []string, names []string, low, high []int64) *charts.Bar {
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
	chart.SetXAxis(labels).
		AddSeries(i18n.T(ctx, "site.reports.interventions.low"), bars(low), charts.WithItemStyleOpts(opts.ItemStyle{Color: glucoseLow})).
		AddSeries(i18n.T(ctx, "site.reports.interventions.high"), bars(high), charts.WithItemStyleOpts(opts.ItemStyle{Color: glucoseHigh}))
	chart.AddJSFuncs("window.addEventListener('resize', function() { %MY_ECHARTS%.resize(); });")
	return chart
}

// hoursChart is the interventions in each hour of the day, of all the report's days
func hoursChart(ctx context.Context, report *sitemodels.Interventions) *charts.Bar {
	var labels, names []string
	var low, high []int64
	for _, hour := range report.Hours {
		label := hourLabel(ctx, int(hour.Hour))
		labels, names = append(labels, label), append(names, label)
		low, high = append(low, hour.Low), append(high, hour.High)
	}
	return interventionsChart(ctx, labels, names, low, high)
}

// daysChart is the interventions of each day, with the day's time in range as a line on a percent axis on the right.
// With links, tapping a day opens the report of that day.
func daysChart(ctx context.Context, report *sitemodels.Interventions, links bool) *charts.Bar {
	var labels, names, paths []string
	var low, high []int64
	inRange := []opts.LineData{}
	for _, day := range report.Days {
		date, _ := time.Parse(time.DateOnly, day.Date)
		labels, names = append(labels, date.Format("2 Jan")), append(names, date.Format(display.DayLayout))
		paths = append(paths, "'/reports/interventions/day-"+day.Date+"'")
		low, high = append(low, day.Low), append(high, day.High)
		percent := opts.LineData{Name: date.Format(display.DayLayout), Value: "-"}
		if day.TimeInRange != nil {
			percent.Value = *day.TimeInRange
		}
		inRange = append(inRange, percent)
	}
	chart := interventionsChart(ctx, labels, names, low, high)
	chart.ExtendYAxis(opts.YAxis{Type: "value", Min: 0, Max: 100, Position: "right", AxisLabel: &opts.AxisLabel{Formatter: "{value}%"},
		SplitLine: &opts.SplitLine{Show: opts.Bool(false)}})
	line := charts.NewLine()
	line.SetXAxis(labels).AddSeries(i18n.T(ctx, "site.reports.interventions.time_in_range"), inRange,
		charts.WithLineChartOpts(opts.LineChart{YAxisIndex: 1, ConnectNulls: opts.Bool(false), ShowSymbol: opts.Bool(true)}),
		charts.WithItemStyleOpts(opts.ItemStyle{Color: glucoseInRange}), charts.WithLineStyleOpts(opts.LineStyle{Color: glucoseInRange, Width: 2}))
	chart.Overlap(line)
	if !links {
		return chart
	}
	chart.AddJSFuncs("%MY_ECHARTS%.on('click', function (p) { var paths = [" + strings.Join(paths, ",") + "]; if (paths[p.dataIndex]) { window.location.href = paths[p.dataIndex]; } });")
	return chart
}
