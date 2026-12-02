package sitedata

import (
	"bytes"
	"fmt"
	"log/slog"
	"regexp"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/data/sql/sqltiming"
	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/utils/settings"
	"nighttroop.t1d.nz/utils/testutils"
)

// The summary's alarm periods are when each alarm's condition was true in its hours, for the alarms the identity has
// turned on and those it has not, with the identity's settings; an alarm with no period is not in them. A week of
// readings is read once for all the alarms, and the device statuses are not read while no rule asks of them.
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

	sixHours, logged := periods(6)
	// The urgent low is off, so this is when it would have been active: from the first reading under it until the
	// first over it
	require.Equal(t, sitemodels.SummaryAlarmPeriods{Type: "urgent_low", Urgent: true, Enabled: false, Periods: []sitemodels.SummaryAlarmPeriod{{From: at(120), To: at(90)}}}, sixHours["urgent_low"])
	// The low is on, and starts the identity's 10 minutes after the last reading at or over its low
	require.Equal(t, sitemodels.SummaryAlarmPeriods{Type: "low", Enabled: true, Periods: []sitemodels.SummaryAlarmPeriod{{From: at(115), To: at(90)}}}, sixHours["low"])
	// The drop to 50 and the rise from it are fast, and no other alarm's condition was true
	require.Len(t, sixHours["fast_drop"].Periods, 1)
	require.Len(t, sixHours["fast_rise"].Periods, 1)
	for _, none := range []string{"urgent_high", "high", "no_data", "device_battery"} {
		require.NotContains(t, sixHours, none)
	}
	require.Len(t, regexp.MustCompile(`query=AlarmGlucoseReadings `).FindAllString(logged, -1), 1, logged)
	require.NotContains(t, logged, "query=DeviceStatusesSince")

	// Of a week, the low of a day ago is a period too, and the readings are still read once
	week, logged := periods(7 * 24)
	require.Len(t, week["low"].Periods, 2)
	require.Len(t, week["urgent_low"].Periods, 1)
	require.Len(t, regexp.MustCompile(`query=AlarmGlucoseReadings `).FindAllString(logged, -1), 1, logged)
}
