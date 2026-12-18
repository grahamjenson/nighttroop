package site_templ

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/settings"
)

// A snoozed alarm's row has the alarm's name, and a badge of when its snooze ends, in the settings' timezone and time
// format with no seconds. An alerting alarm says no time
func TestAlarmRowSaysWhenASnoozeEnds(t *testing.T) {
	until := new(time.Date(2026, 1, 15, 1, 35, 20, 0, time.UTC).UnixMilli())
	site := func(s settings.Settings) context.Context {
		return httputils.CreateSiteContext(context.Background(), nil, nil, nil, &controldb.Site{SettingsJson: settings.StoredOf(s)}, "site", "", 0, 0, "")
	}
	tests := []struct {
		name  string
		ctx   context.Context
		alarm sitemodels.SiteAlarm
		want  string
	}{
		{"the default settings are UTC on a 24 hour clock", site(settings.Settings{}), sitemodels.SiteAlarm{SnoozedUntil: until}, "Snoozed until 01:35<"},
		{"the site's timezone", site(settings.Settings{Timezone: new("Pacific/Auckland")}), sitemodels.SiteAlarm{SnoozedUntil: until}, "Snoozed until 14:35<"},
		{"a 12 hour clock", site(settings.Settings{Timezone: new("Pacific/Auckland"), TimeFormat: new("hh:mm:ss a")}), sitemodels.SiteAlarm{SnoozedUntil: until}, "Snoozed until 02:35 PM<"},
		{"with no site, as when rendered alone", context.Background(), sitemodels.SiteAlarm{SnoozedUntil: until}, "Snoozed until 01:35<"},
		{"alerting", site(settings.Settings{}), sitemodels.SiteAlarm{Alerting: true}, ">Urgent high<"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.alarm.ID = "urgent_high"
			var html bytes.Buffer
			require.NoError(t, AlarmRow(&tt.alarm).Render(tt.ctx, &html))
			require.Contains(t, html.String(), tt.want)
			require.Contains(t, html.String(), "Urgent high<")
			require.NotContains(t, html.String(), "Snoozed:")
		})
	}
}

// An alarm that is not alerting and has no snooze is quieted by a louder one, so the banner has no row for it:
// beside the louder one alerting, and beside it snoozed, where it would say the quieted one is snoozed
func TestAlarmBannerLeavesOutAQuietedAlarm(t *testing.T) {
	until := new(time.Date(2026, 1, 15, 1, 35, 20, 0, time.UTC).UnixMilli())
	high := &sitemodels.SiteAlarm{ID: "high", Active: true}
	tests := []struct {
		name   string
		louder sitemodels.SiteAlarm
		want   string
	}{
		{"its louder alarm is alerting", sitemodels.SiteAlarm{Alerting: true}, "Urgent alarm<"},
		{"its louder alarm is snoozed", sitemodels.SiteAlarm{SnoozedUntil: until}, "Snoozed until 01:35<"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.louder.ID, tt.louder.Urgent, tt.louder.Active = "urgent_high", true, true
			var html bytes.Buffer
			require.NoError(t, AlarmBanner([]*sitemodels.SiteAlarm{&tt.louder, high}).Render(context.Background(), &html))
			require.Contains(t, html.String(), tt.want)
			require.NotContains(t, html.String(), "site--alarms--alarm-high")
			require.NotContains(t, html.String(), "High")
		})
	}
	var html bytes.Buffer
	require.NoError(t, AlarmRow(high).Render(context.Background(), &html))
	require.Empty(t, html.String())
}

// An alerting alarm says what set it off, by its rule's settings, in the settings' units, and since when; and has a
// button for each length it can be snoozed for, an urgent one up to an hour. With no settings it says nothing of them.
func TestAlarmRowSaysWhatSetItOff(t *testing.T) {
	mmol := httputils.CreateSiteContext(context.Background(), nil, nil, nil, &controldb.Site{SettingsJson: settings.StoredOf(settings.Settings{Units: new(consts.UnitsMMOLL)})}, "site", "", 0, 0, "")
	since := new(time.Date(2026, 1, 15, 1, 35, 20, 0, time.UTC).UnixMilli())
	tests := []struct {
		name  string
		alarm sitemodels.SiteAlarm
		want  []string
		not   []string
	}{
		{"an urgent low", sitemodels.SiteAlarm{ID: "urgent_low", Urgent: true, Threshold: new(3.0), ActiveSince: since},
			[]string{"Glucose under 3.0 mmol/L", "since 01:35", "Urgent alarm<", "snooze-urgent_low-15", "snooze-urgent_low-60", "alarm-urgent"}, []string{"snooze-urgent_low-120"}},
		{"a high for minutes", sitemodels.SiteAlarm{ID: "high", Threshold: new(10.0), Minutes: new(int64(90))},
			[]string{"Glucose over 10.0 mmol/L for 1 h 30 min", "snooze-high-120", "alarm-warning", "Alarm<"}, []string{"since"}},
		{"a battery", sitemodels.SiteAlarm{ID: "device_battery", Threshold: new(20.0), Minutes: new(int64(30))}, []string{"Battery under 20%, or no status for 30 min"}, nil},
		{"no settings", sitemodels.SiteAlarm{ID: "no_data"}, []string{"No data<"}, []string{"No glucose reading"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.alarm.Alerting = true
			var html bytes.Buffer
			require.NoError(t, AlarmRow(&tt.alarm).Render(mmol, &html))
			for _, want := range tt.want {
				require.Contains(t, html.String(), want)
			}
			for _, not := range tt.not {
				require.NotContains(t, html.String(), not)
			}
		})
	}
}
