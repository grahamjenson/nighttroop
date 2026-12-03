package site_summary_templ

import (
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/models/sitemodels"
)

// The alarm bar shows one alarm at a time: of those whose condition was true, one that is on before one that is off,
// then the first as they are given, which is the most urgent first
func TestAlarmBarShowsTheMostImportantAlarmAtEachTime(t *testing.T) {
	kind := func(name string, on bool, periods ...sitemodels.SummaryAlarmPeriod) sitemodels.SummaryAlarmPeriods {
		return sitemodels.SummaryAlarmPeriods{Type: name, Enabled: on, Periods: periods}
	}
	tests := []struct {
		name  string
		kinds []sitemodels.SummaryAlarmPeriods
		want  []alarmSpan
	}{
		{"no alarm", nil, nil},
		{"an alarm with no period", []sitemodels.SummaryAlarmPeriods{kind("low", true)}, nil},
		{"one alarm keeps its periods", []sitemodels.SummaryAlarmPeriods{kind("low", true, sitemodels.SummaryAlarmPeriod{From: 10, To: 20}, sitemodels.SummaryAlarmPeriod{From: 30, To: 40})},
			[]alarmSpan{{"low", true, 10, 20, false}, {"low", true, 30, 40, false}}},
		{"the first given is over the ones after it, which show where it is not",
			[]sitemodels.SummaryAlarmPeriods{kind("urgent_low", true, sitemodels.SummaryAlarmPeriod{From: 20, To: 30}), kind("low", true, sitemodels.SummaryAlarmPeriod{From: 10, To: 40}),
				kind("fast_drop", true, sitemodels.SummaryAlarmPeriod{From: 5, To: 25})},
			[]alarmSpan{{"fast_drop", true, 5, 10, false}, {"low", true, 10, 20, false}, {"urgent_low", true, 20, 30, false}, {"low", true, 30, 40, false}}},
		{"an alarm that is on is over a more urgent one that is off",
			[]sitemodels.SummaryAlarmPeriods{kind("urgent_low", false, sitemodels.SummaryAlarmPeriod{From: 10, To: 40}), kind("low", true, sitemodels.SummaryAlarmPeriod{From: 20, To: 30})},
			[]alarmSpan{{"urgent_low", false, 10, 20, false}, {"low", true, 20, 30, false}, {"urgent_low", false, 30, 40, false}}},
		{"alarms that are off are as they are given",
			[]sitemodels.SummaryAlarmPeriods{kind("high", false, sitemodels.SummaryAlarmPeriod{From: 10, To: 30}), kind("fast_rise", false, sitemodels.SummaryAlarmPeriod{From: 0, To: 20})},
			[]alarmSpan{{"fast_rise", false, 0, 10, false}, {"high", false, 10, 30, false}}},
		{"an alarm that is always under another is not on the bar",
			[]sitemodels.SummaryAlarmPeriods{kind("urgent_low", true, sitemodels.SummaryAlarmPeriod{From: 10, To: 40}), kind("low", true, sitemodels.SummaryAlarmPeriod{From: 20, To: 30})},
			[]alarmSpan{{"urgent_low", true, 10, 40, false}}},
		{"periods that meet are one span, and a gap between periods is not",
			[]sitemodels.SummaryAlarmPeriods{kind("low", true, sitemodels.SummaryAlarmPeriod{From: 10, To: 20}, sitemodels.SummaryAlarmPeriod{From: 20, To: 30}), kind("high", true, sitemodels.SummaryAlarmPeriod{From: 50, To: 60})},
			[]alarmSpan{{"low", true, 10, 30, false}, {"high", true, 50, 60, false}}},
		{"a part an alarm was snoozed for is a span of its own",
			[]sitemodels.SummaryAlarmPeriods{kind("low", true, sitemodels.SummaryAlarmPeriod{From: 10, To: 40, Snoozed: []sitemodels.SummaryAlarmSnooze{{From: 20, To: 30}}})},
			[]alarmSpan{{"low", true, 10, 20, false}, {"low", true, 20, 30, true}, {"low", true, 30, 40, false}}},
		{"a snoozed part under a more important alarm is not on the bar, and a snoozed part of that alarm is",
			[]sitemodels.SummaryAlarmPeriods{kind("urgent_low", true, sitemodels.SummaryAlarmPeriod{From: 20, To: 30, Snoozed: []sitemodels.SummaryAlarmSnooze{{From: 25, To: 30}}}),
				kind("low", true, sitemodels.SummaryAlarmPeriod{From: 10, To: 40, Snoozed: []sitemodels.SummaryAlarmSnooze{{From: 15, To: 22}}})},
			[]alarmSpan{{"low", true, 10, 15, false}, {"low", true, 15, 20, true}, {"urgent_low", true, 20, 25, false}, {"urgent_low", true, 25, 30, true}, {"low", true, 30, 40, false}}},
		{"two snoozes of one period, and the snooze of one period is not that of the next",
			[]sitemodels.SummaryAlarmPeriods{kind("high", true, sitemodels.SummaryAlarmPeriod{From: 10, To: 40, Snoozed: []sitemodels.SummaryAlarmSnooze{{From: 10, To: 15}, {From: 35, To: 40}}}, sitemodels.SummaryAlarmPeriod{From: 40, To: 50})},
			[]alarmSpan{{"high", true, 10, 15, true}, {"high", true, 15, 35, false}, {"high", true, 35, 40, true}, {"high", true, 40, 50, false}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, alarmBar(tt.kinds))
		})
	}
}
