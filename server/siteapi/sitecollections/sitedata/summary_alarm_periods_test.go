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
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/data/sql/sqltiming"
	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/utils/settings"
	"nighttroop.t1d.nz/utils/testutils"
)

// The summary's alarm periods are when each alarm's condition was true in its hours, for the alarms the identity has
// turned on and those it has not, with the identity's settings; an alarm with no period is not in them. A week of
// readings is read once for all the alarms, and the device statuses are not read while no rule asks of them. The parts
// of a period the identity had its alarm snoozed for are from its alarm events, read once for all the alarms.
func TestSummaryAlarmPeriods(t *testing.T) {
	siteContext := summarySite(t)
	ctx, q, now := t.Context(), siteContext.SiteDB.Queries(), time.Now().Truncate(time.Minute)
	at := func(minutes int) int64 { return now.Add(-time.Duration(minutes) * time.Minute).UnixMilli() }
	// A week of readings 5 minutes apart at 100 mg/dL, but for 50 from 120 until 95 minutes ago, under the urgent low
	// of 56 and the identity's low of 80, and 75 for 20 minutes a day ago, under that low but not in a summary of 6
	// hours
	for i := range 7 * 288 {
		mgdl := 100.0
		if i >= 19 && i <= 24 {
			mgdl = 50
		} else if i >= 288 && i <= 291 {
			mgdl = 75
		}
		_, err := q.CreateGlucoseReading(ctx, sitedb.CreateGlucoseReadingParams{ID: fmt.Sprint("reading", i), Mgdl: mgdl, ReadingType: "sgv", OccurredAt: at(i * 5), CreatedByIdentityName: "test"})
		require.NoError(t, err)
	}
	// The identity has the low on, at its own 80 mg/dL after 10 minutes, and the urgent low off
	siteContext.IdentityModel.SettingsJson = settings.StoredOf(settings.Settings{Range: settings.GlucoseRange{LowMgdl: new(int64(80))},
		Alarms: settings.Alarms{Low: settings.TimedAlarm{Enabled: new(true), Minutes: new(int64(10))}}})

	// The identity snoozed its low 100 minutes ago for 30 minutes, and another identity its own from 110 minutes ago.
	// Each has other events, which are not snoozes: the alarm, closed and still open, and a push.
	minutes := func(n int64) *int64 { return new(n * 60000) }
	snooze := func(identity int64, alarm, kind string, from int, duration *int64) {
		event := sitedb.CreateAlarmEventParams{IdentityID: identity, AlarmType: alarm, Kind: kind, OccurredAt: at(from), DurationMs: duration}
		require.NoError(t, db.RecordAlarmEvent(ctx, q, event, nil))
	}
	me := siteContext.IdentityModel.ID
	snooze(me, "low", db.AlarmActive, 115, minutes(25))
	snooze(me, "low", db.AlarmSnoozed, 100, minutes(30))
	snooze(me, "low", db.AlarmPushed, 115, nil)
	snooze(me, "low", db.AlarmActive, 60, nil)
	snooze(me+1, "low", db.AlarmSnoozed, 110, minutes(30))

	periods := func(hours int) (map[string]sitemodels.SummaryAlarmPeriods, string) {
		var logged bytes.Buffer
		testutils.UseLogHandler(t, slog.NewTextHandler(&logged, nil))
		sqltiming.SetSlowThreshold(time.Nanosecond)
		defer sqltiming.SetSlowThreshold(0)
		summary := &sitemodels.Summary{Since: at(hours * 60)}
		started := time.Now()
		require.Nil(t, addAlarmPeriods(ctx, q, summary, siteContext))
		t.Logf("the alarm periods of %d hours took %s", hours, time.Since(started))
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
	// The low is on, and starts the identity's 10 minutes after the last reading at or over its low. No part of it is
	// quiet, as the urgent low is off. It was snoozed from the identity's own snooze until the period ended, before
	// the snooze did: another identity's snooze, and the low's other events, are not its snoozes.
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
	require.Len(t, regexp.MustCompile(`query=AlarmEventsOfRange `).FindAllString(logged, -1), 1, logged)

	// Of a week, the low of a day ago is a period too, and the readings are still read once
	week, logged := periods(7 * 24)
	require.Len(t, week["low"].Periods, 2)
	require.Len(t, week["urgent_low"].Periods, 1)
	require.Len(t, regexp.MustCompile(`query=CGMReadingsBefore `).FindAllString(logged, -1), 1, logged)
	require.Len(t, regexp.MustCompile(`query=AlarmEventsOfRange `).FindAllString(logged, -1), 1, logged)
	require.Equal(t, []sitemodels.SummaryAlarmSnooze{{From: at(100), To: at(90)}}, week["low"].Periods[1].Snoozed)
	require.Empty(t, week["low"].Periods[0].Snoozed)
}

// The snoozed parts of a period, from 100 until 200, are each of its alarm's snoozes from when it was made for its
// duration, or until the period ended. A snooze made during another takes its place, whether the one before was
// recorded as cut short, as it is when the second is made, or not.
func TestSnoozedParts(t *testing.T) {
	event := func(alarm, kind string, at int64, duration *int64) *sitedb.AlarmEvent {
		return &sitedb.AlarmEvent{AlarmType: alarm, Kind: kind, OccurredAt: at, DurationMs: duration}
	}
	snooze := func(at, until int64) *sitedb.AlarmEvent { return event("low", db.AlarmSnoozed, at, new(until-at)) }
	part := func(from, to int64) sitemodels.SummaryAlarmSnooze { return sitemodels.SummaryAlarmSnooze{From: from, To: to} }
	tests := []struct {
		name string
		// oldest first, as they happened
		events []*sitedb.AlarmEvent
		want   []sitemodels.SummaryAlarmSnooze
	}{
		{"no event", nil, []sitemodels.SummaryAlarmSnooze{}},
		{"a snooze inside the period", []*sitedb.AlarmEvent{snooze(120, 150)}, []sitemodels.SummaryAlarmSnooze{part(120, 150)}},
		{"a snooze that starts before the period", []*sitedb.AlarmEvent{snooze(80, 130)}, []sitemodels.SummaryAlarmSnooze{part(100, 130)}},
		{"a snooze that ends after the period", []*sitedb.AlarmEvent{snooze(180, 230)}, []sitemodels.SummaryAlarmSnooze{part(180, 200)}},
		{"a snooze over all of the period", []*sitedb.AlarmEvent{snooze(50, 250)}, []sitemodels.SummaryAlarmSnooze{part(100, 200)}},
		{"a snooze that ended before the period, and one made after it", []*sitedb.AlarmEvent{snooze(50, 100), snooze(200, 230)}, []sitemodels.SummaryAlarmSnooze{}},
		{"a snooze of another alarm", []*sitedb.AlarmEvent{event("urgent_low", db.AlarmSnoozed, 120, new(int64(30)))}, []sitemodels.SummaryAlarmSnooze{}},
		{"an event that is not a snooze", []*sitedb.AlarmEvent{event("low", db.AlarmActive, 100, new(int64(50))), event("low", db.AlarmActive, 160, nil), event("low", db.AlarmPushed, 120, nil)},
			[]sitemodels.SummaryAlarmSnooze{}},
		{"two snoozes", []*sitedb.AlarmEvent{snooze(110, 130), snooze(150, 170)}, []sitemodels.SummaryAlarmSnooze{part(110, 130), part(150, 170)}},
		{"a second snooze as the first ends is one part", []*sitedb.AlarmEvent{snooze(110, 130), snooze(130, 160)}, []sitemodels.SummaryAlarmSnooze{part(110, 160)}},
		{"a second snooze during the first makes it longer", []*sitedb.AlarmEvent{snooze(110, 140), snooze(120, 150)}, []sitemodels.SummaryAlarmSnooze{part(110, 150)}},
		{"a second snooze during the first makes it shorter", []*sitedb.AlarmEvent{snooze(110, 190), snooze(120, 150)}, []sitemodels.SummaryAlarmSnooze{part(110, 150)}},
		{"a first snooze recorded as cut short by the second", []*sitedb.AlarmEvent{snooze(110, 120), snooze(120, 150)}, []sitemodels.SummaryAlarmSnooze{part(110, 150)}},
		{"a snooze with no duration", []*sitedb.AlarmEvent{event("low", db.AlarmSnoozed, 120, nil)}, []sitemodels.SummaryAlarmSnooze{}},
		{"a second snooze before the period ends the first before it", []*sitedb.AlarmEvent{snooze(50, 150), snooze(60, 90)}, []sitemodels.SummaryAlarmSnooze{}},
		{"a second snooze after the period, during the first", []*sitedb.AlarmEvent{snooze(150, 300), snooze(250, 400)}, []sitemodels.SummaryAlarmSnooze{part(150, 200)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The events are read the newest first
			newest := slices.Clone(tt.events)
			slices.Reverse(newest)
			require.Equal(t, tt.want, snoozedParts(newest, "low", 100, 200))
		})
	}
}

// A part of an alarm's period is quiet while the louder alarm that quiets it is on and was active too: the low under
// the urgent low, and the predicted low under the low. An alarm that is off is not quiet and quiets none.
func TestSummaryAlarmPeriodsAreQuietUnderALouderAlarm(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	at := func(minutes int) int64 { return now.Add(-time.Duration(minutes) * time.Minute).UnixMilli() }
	none := [][]sitemodels.SummaryAlarmQuiet{{}}
	underUrgentLow := [][]sitemodels.SummaryAlarmQuiet{{{From: at(40), To: at(25), By: "urgent_low"}}}
	underLow := [][]sitemodels.SummaryAlarmQuiet{{{From: at(50), To: at(25), By: "low"}}}
	tests := []struct {
		name               string
		urgentLow, low     bool
		wantLow, wantAhead [][]sitemodels.SummaryAlarmQuiet
	}{
		{"the urgent low and the low are on", true, true, underUrgentLow, underLow},
		{"the urgent low is off", false, true, none, underLow},
		{"the low is off", true, false, none, none},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			siteContext := summarySite(t)
			ctx, q := t.Context(), siteContext.SiteDB.Queries()
			// Readings 5 minutes apart, the newest first: falling 10 a reading from 70 minutes ago to 50 from 40 until 30
			// minutes ago, under the urgent low of 56, then 65 until 15 minutes ago, under the low of 72, then 100. So
			// the urgent low is from 40 until 25 minutes ago, the low, after its 5 minutes, from 50 until 10, and the
			// predicted low from 60 until 25, when glucose stops falling.
			for i, mgdl := range []float64{100, 100, 100, 65, 65, 65, 50, 50, 50, 60, 70, 80, 90, 100, 100} {
				_, err := q.CreateGlucoseReading(ctx, sitedb.CreateGlucoseReadingParams{ID: fmt.Sprint("reading", i), Mgdl: mgdl, ReadingType: "sgv", OccurredAt: at(i * 5), CreatedByIdentityName: "test"})
				require.NoError(t, err)
			}
			siteContext.IdentityModel.SettingsJson = settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(tt.urgentLow)},
				Low: settings.TimedAlarm{Enabled: new(tt.low), Minutes: new(int64(5))}, LowPrediction: settings.TimedAlarm{Enabled: new(true), Minutes: new(int64(20))}}})
			summary := &sitemodels.Summary{Since: at(6 * 60)}
			require.Nil(t, addAlarmPeriods(ctx, q, summary, siteContext))
			quiet := map[string][][]sitemodels.SummaryAlarmQuiet{}
			for _, alarm := range summary.AlarmPeriods {
				for _, period := range alarm.Periods {
					quiet[alarm.Type] = append(quiet[alarm.Type], period.Quiet)
				}
			}
			require.Equal(t, none, quiet["urgent_low"])
			require.Equal(t, tt.wantLow, quiet["low"])
			require.Equal(t, tt.wantAhead, quiet["predicted_low"])
		})
	}
}
