package sitedata

import (
	"bytes"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/alarmsdb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/data/sql/sqltiming"
	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/settings"
	"nighttroop.t1d.nz/utils/testutils"
)

// The summary's alarm periods of an alarm the identity has on are each time its alarm machine was active, from its
// own alarm transitions, read once for all the alarms; those of an alarm it has off are when its condition was true,
// with its settings. An alarm with no period is not in them. A week of readings is read once for the alarms that are
// off, and the device statuses are not read while no rule asks of them.
func TestSummaryAlarmPeriods(t *testing.T) {
	siteContext := summarySite(t)
	ctx, q, now := t.Context(), siteContext.SiteDB.Queries(), time.Now().Truncate(time.Minute)
	at := func(minutes int) int64 { return now.Add(-time.Duration(minutes) * time.Minute).UnixMilli() }
	// A week of readings 5 minutes apart at 100 mg/dL, but for 50 from 120 until 95 minutes ago, under the urgent low
	// of 56
	for i := range 7 * 288 {
		mgdl := 100.0
		if i >= 19 && i <= 24 {
			mgdl = 50
		}
		_, err := q.CreateGlucoseReading(ctx, sitedb.CreateGlucoseReadingParams{ID: fmt.Sprint("reading", i), Mgdl: mgdl, ReadingType: "sgv", OccurredAt: at(i * 5), CreatedByIdentityName: "test"})
		require.NoError(t, err)
	}
	// The identity has the low on, and the urgent low off
	siteContext.IdentityModel.SettingsJson = settings.StoredOf(settings.Settings{Alarms: settings.Alarms{Low: settings.TimedAlarm{Enabled: new(true)}}})

	// The checker found the identity's low a day ago for 20 minutes, and 115 minutes ago until 90, snoozed from 100,
	// as the site's Snooze button does. It found another identity's low from 110 minutes ago.
	me := siteContext.IdentityModel.ID
	step := func(identity int64, minutes int, active ...alarms.Type) {
		require.NoError(t, siteContext.ControlDB.WriteAlarms(ctx, func(alarmsQ *alarmsdb.Queries) error {
			rows, err := db.ReadMachines(ctx, alarmsQ, siteContext.SiteID)
			if err != nil {
				return err
			}
			rules := map[alarms.Type]bool{}
			for _, t := range active {
				rules[t] = true
			}
			r, err := alarms.Step(rows.Of(identity), alarms.Input{Alarms: []alarms.Alarm{alarms.LowAlarm{Mgdl: 72}}, Active: rules, Now: at(minutes)})
			if err != nil {
				return err
			}
			_, _, err = db.WriteStep(ctx, alarmsQ, siteContext.SiteID, identity, rows, r)
			return err
		}))
	}
	step(me, 24*60, alarms.Low)
	step(me, 24*60-20)
	step(me+1, 110, alarms.Low)
	step(me, 115, alarms.Low)
	require.NoError(t, siteContext.ControlDB.WriteAlarms(ctx, func(alarmsQ *alarmsdb.Queries) error {
		_, err := db.SnoozeAlarms(ctx, alarmsQ, siteContext.SiteID, me, []alarms.Type{alarms.Low}, at(100), at(70), alarms.BySite)
		return err
	}))
	step(me, 100, alarms.Low)
	step(me, 90)

	periods := func(hours int) (map[string]sitemodels.SummaryAlarmPeriods, string) {
		var logged bytes.Buffer
		testutils.UseLogHandler(t, slog.NewTextHandler(&logged, nil))
		sqltiming.SetSlowThreshold(time.Nanosecond)
		defer sqltiming.SetSlowThreshold(0)
		summary := &sitemodels.Summary{Since: at(hours * 60)}
		require.Nil(t, addAlarmPeriods(ctx, q, summary, siteContext))
		byType := map[string]sitemodels.SummaryAlarmPeriods{}
		for _, alarm := range summary.AlarmPeriods {
			byType[alarm.Type] = alarm
		}
		return byType, logged.String()
	}

	none, awake := []sitemodels.SummaryAlarmQuiet{}, []sitemodels.SummaryAlarmSnooze{}
	sixHours, logged := periods(6)
	// The urgent low is off, so this is when it would have been active: from the first reading under it until the
	// first over it
	require.Equal(t, sitemodels.SummaryAlarmPeriods{Type: "urgent_low", Urgent: true, Enabled: false, Periods: []sitemodels.SummaryAlarmPeriod{{From: at(120), To: at(90), Quiet: none, Snoozed: awake}}}, sixHours["urgent_low"])
	// The low is on, so this is what the checker found of the identity's own low, and the part it was snoozed for
	require.Equal(t, sitemodels.SummaryAlarmPeriods{Type: "low", Enabled: true, Periods: []sitemodels.SummaryAlarmPeriod{{From: at(115), To: at(90), Quiet: none,
		Snoozed: []sitemodels.SummaryAlarmSnooze{{From: at(100), To: at(90)}}}}}, sixHours["low"])
	// The drop to 50 and the rise from it are fast, and no other alarm's condition was true
	require.Len(t, sixHours["fast_drop"].Periods, 1)
	require.Len(t, sixHours["fast_rise"].Periods, 1)
	for _, never := range []string{"urgent_high", "high", "no_data", "device_battery"} {
		require.NotContains(t, sixHours, never)
	}
	require.Len(t, regexp.MustCompile(`query=CGMReadingsBefore `).FindAllString(logged, -1), 1, logged)
	require.NotContains(t, logged, "query=DeviceStatusesSince")
	require.Len(t, regexp.MustCompile(`query=AlarmTransitionsOfRange `).FindAllString(logged, -1), 1, logged)

	// Of a week, the low of a day ago is a period too, and the readings and transitions are still read once
	week, logged := periods(7 * 24)
	require.Equal(t, []sitemodels.SummaryAlarmPeriod{{From: at(24 * 60), To: at(24*60 - 20), Quiet: none, Snoozed: awake},
		{From: at(115), To: at(90), Quiet: none, Snoozed: []sitemodels.SummaryAlarmSnooze{{From: at(100), To: at(90)}}}}, week["low"].Periods)
	require.Len(t, regexp.MustCompile(`query=CGMReadingsBefore `).FindAllString(logged, -1), 1, logged)
	require.Len(t, regexp.MustCompile(`query=AlarmTransitionsOfRange `).FindAllString(logged, -1), 1, logged)
}

// The periods of an alarm that is on, from 100 until now, 200, are each time its machine was active, from when it went
// from inactive until it went back, with the parts it was quiet or snoozed for
func TestRecordedPeriods(t *testing.T) {
	transition := func(alarm string, state alarms.State, at, ended int64) *alarmsdb.AlarmTransition {
		var endedAt *int64
		if ended != 0 {
			endedAt = &ended
		}
		return &alarmsdb.AlarmTransition{AlarmType: alarm, State: string(state), OccurredAt: at, EndedAt: endedAt}
	}
	low := func(state alarms.State, at, ended int64) *alarmsdb.AlarmTransition {
		return transition("low", state, at, ended)
	}
	period := func(from, to int64) sitemodels.SummaryAlarmPeriod {
		return sitemodels.SummaryAlarmPeriod{From: from, To: to, Quiet: []sitemodels.SummaryAlarmQuiet{}, Snoozed: []sitemodels.SummaryAlarmSnooze{}}
	}
	withParts := func(p sitemodels.SummaryAlarmPeriod, quiet []sitemodels.SummaryAlarmQuiet, snoozed []sitemodels.SummaryAlarmSnooze) sitemodels.SummaryAlarmPeriod {
		p.Quiet, p.Snoozed = append(p.Quiet, quiet...), append(p.Snoozed, snoozed...)
		return p
	}
	tests := []struct {
		name        string
		transitions []*alarmsdb.AlarmTransition
		want        []sitemodels.SummaryAlarmPeriod
	}{
		{"alerting until it clears", []*alarmsdb.AlarmTransition{low(alarms.Alerting, 120, 150), low(alarms.Inactive, 150, 0)}, []sitemodels.SummaryAlarmPeriod{period(120, 150)}},
		{"a repeat is of the same period", []*alarmsdb.AlarmTransition{low(alarms.Alerting, 120, 130), low(alarms.Alerting, 130, 150), low(alarms.Inactive, 150, 0)}, []sitemodels.SummaryAlarmPeriod{period(120, 150)}},
		{"active until now", []*alarmsdb.AlarmTransition{low(alarms.Alerting, 170, 0)}, []sitemodels.SummaryAlarmPeriod{period(170, 200)}},
		{"active from before the start", []*alarmsdb.AlarmTransition{low(alarms.Alerting, 50, 130), low(alarms.Inactive, 130, 0)}, []sitemodels.SummaryAlarmPeriod{period(100, 130)}},
		{"cleared before the start", []*alarmsdb.AlarmTransition{low(alarms.Alerting, 50, 90), low(alarms.Inactive, 90, 0)}, []sitemodels.SummaryAlarmPeriod{}},
		{"two periods", []*alarmsdb.AlarmTransition{low(alarms.Alerting, 110, 120), low(alarms.Inactive, 120, 140), low(alarms.Alerting, 140, 150), low(alarms.Inactive, 150, 0)},
			[]sitemodels.SummaryAlarmPeriod{period(110, 120), period(140, 150)}},
		{"quiet under the louder alarm", []*alarmsdb.AlarmTransition{low(alarms.Alerting, 110, 120), low(alarms.Quiet, 120, 140), low(alarms.Alerting, 140, 150), low(alarms.Inactive, 150, 0)},
			[]sitemodels.SummaryAlarmPeriod{withParts(period(110, 150), []sitemodels.SummaryAlarmQuiet{{From: 120, To: 140, By: "urgent_low"}}, nil)}},
		{"snoozed", []*alarmsdb.AlarmTransition{low(alarms.Alerting, 110, 120), low(alarms.Snoozed, 120, 0)},
			[]sitemodels.SummaryAlarmPeriod{withParts(period(110, 200), nil, []sitemodels.SummaryAlarmSnooze{{From: 120, To: 200}})}},
		{"another alarm", []*alarmsdb.AlarmTransition{transition("urgent_low", alarms.Alerting, 120, 0)}, []sitemodels.SummaryAlarmPeriod{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The transitions are read the newest first
			newest := slices.Clone(tt.transitions)
			slices.Reverse(newest)
			require.Equal(t, tt.want, recordedPeriods(newest, alarms.LowAlarm{Mgdl: 72}, 100, 200))
		})
	}
}
