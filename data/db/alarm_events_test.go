package db_test

import (
	"database/sql"
	"encoding/hex"
	"fmt"
	"math/rand"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/retention"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils/testutils"
)

// Alarm events are rows for 7 days, or for the site's hot days when they are fewer. A day that ended is packaged into
// its own cold day, not the day's events, and its rows are deleted once they are that old. A read of a time range
// gives the same events before and after, each once, the newest first, of the site or of one identity.
func TestPackagingAlarmEvents(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	hotDays := cfg.RetentionHotDays
	t.Cleanup(func() { cfg.RetentionHotDays = hotDays })
	ctx, q := t.Context(), site.SiteDB.Queries()
	today := time.Now().UTC().Truncate(24 * time.Hour)
	old, recent := today.AddDate(0, 0, -8), today.AddDate(0, 0, -5)
	record := func(at time.Time, identity int64, alarm, kind string, until *int64, details any) {
		require.NoError(t, db.RecordAlarmEvent(ctx, q, sitedb.CreateAlarmEventParams{IdentityID: identity, AlarmType: alarm, Kind: kind, UntilAt: until, OccurredAt: at.UnixMilli()}, details))
	}
	why := db.AlarmStartedDetails{Rule: "last(glucose) < $urgent_low", Vars: map[string]any{"urgent_low": 56.0}}
	snoozedUntil := old.Add(2 * time.Hour).UnixMilli()
	record(old.Add(time.Hour), 1, "urgent_low", db.AlarmStarted, nil, why)
	record(old.Add(time.Hour+time.Second), 1, "urgent_low", db.AlarmPushed, nil, map[string]any{"device": "phone"})
	record(old.Add(time.Hour+time.Minute), 1, "urgent_low", db.AlarmSnoozed, &snoozedUntil, nil)
	record(old.Add(3*time.Hour), 1, "urgent_low", db.AlarmCleared, nil, nil)
	record(old.Add(4*time.Hour), 2, "high", db.AlarmStarted, nil, nil)
	record(recent.Add(time.Hour), 2, "high", db.AlarmCleared, nil, nil)
	record(today.Add(time.Minute), 1, "no_data", db.AlarmStarted, nil, nil)

	// read is the alarm events of the 10 days to now, of an identity or of all, without when each was written, which a
	// cold day does not keep
	read := func(identity *int64, limit int) []sitedb.AlarmEvent {
		events, err := db.AlarmEvents(ctx, q, today.AddDate(0, 0, -10).UnixMilli(), time.Now().UnixMilli()+1, identity, limit)
		require.NoError(t, err)
		var read []sitedb.AlarmEvent
		for _, event := range events {
			read = append(read, *event)
			read[len(read)-1].CreatedAt = 0
		}
		return read
	}
	rows := func() []string {
		rows, err := q.AlarmEventsOfRange(ctx, sitedb.AlarmEventsOfRangeParams{To: time.Now().UnixMilli() + 1, Limit: 100})
		require.NoError(t, err)
		var kinds []string
		for _, row := range rows {
			kinds = append(kinds, row.AlarmType+" "+row.Kind)
		}
		return kinds
	}
	cold := func(kind string, of time.Time) (retention.EventsDay, error) {
		row, err := q.GetColdDay(ctx, sitedb.GetColdDayParams{Kind: kind, Date: of.Format(time.DateOnly)})
		if err != nil {
			return retention.EventsDay{}, err
		}
		_, day, err := retention.ReadEvents(row.Body)
		require.NoError(t, err)
		return day, nil
	}
	packageSite := func() {
		_, err := controlDB.PackageSite(ctx, site.SiteDB.Subdomain)
		require.NoError(t, err)
	}

	before := read(nil, 100)
	require.Len(t, before, 7)
	require.Equal(t, []any{"no_data", db.AlarmStarted, "urgent_low", db.AlarmStarted}, []any{before[0].AlarmType, before[0].Kind, before[6].AlarmType, before[6].Kind})
	require.JSONEq(t, `{"rule":"last(glucose) < $urgent_low","vars":{"urgent_low":56}}`, *before[6].DetailsJson)
	require.Equal(t, snoozedUntil, *before[4].UntilAt)
	packageSite()

	// The day 8 days ago is in its own cold day, the oldest first, and its rows are deleted. The day 5 days ago is
	// packaged too, and keeps its row, as today's event does, which is not packaged yet.
	require.Equal(t, []string{"no_data started", "high cleared"}, rows())
	day, err := cold(retention.AlarmEventsKind, old)
	require.NoError(t, err)
	require.Len(t, day.Events, 5)
	require.Equal(t, map[string]any{"k": "alarm_events", "id": before[4].ID, "occurred_at": float64(old.Add(time.Hour + time.Minute).UnixMilli()), "identity_id": 1.0,
		"alarm_type": "urgent_low", "kind": db.AlarmSnoozed, "until_at": float64(snoozedUntil)}, day.Events[2])
	_, err = cold(retention.AlarmEventsKind, recent)
	require.NoError(t, err)
	_, err = cold(retention.AlarmEventsKind, today)
	require.ErrorIs(t, err, sql.ErrNoRows)
	// The day's events, what a person did, have none of them
	_, err = cold(retention.EventsKind, old)
	require.ErrorIs(t, err, sql.ErrNoRows)

	// A read gives what it gave before: the cold days' events as rows, and each event that is both once
	require.Equal(t, before, read(nil, 100))
	require.Equal(t, before[:3], read(nil, 3))
	ofTwo := read(new(int64(2)), 100)
	require.Equal(t, []sitedb.AlarmEvent{before[1], before[2]}, ofTwo)
	require.Len(t, read(new(int64(1)), 100), 5)

	// Packaged again, nothing changes
	packageSite()
	require.Equal(t, []string{"no_data started", "high cleared"}, rows())
	require.Equal(t, before, read(nil, 100))

	// A site with fewer hot days than 7 keeps its alarm events as rows for only those
	cfg.RetentionHotDays = 3
	packageSite()
	require.Equal(t, []string{"no_data started"}, rows())
	require.Equal(t, before, read(nil, 100))
}

// A day with more alarm events than a cold day holds keeps the most important, and says how many it does not have:
// the pushes go first, then the events of the quieter alarms, the newest of them first
func TestADayOfTooManyAlarmEventsKeepsTheMostImportant(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, q := t.Context(), site.SiteDB.Queries()
	day := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -2)
	// 36 events, each with details that do not compress to less than about 750 bytes, so about 20 fit in 16 KB
	random := rand.New(rand.NewSource(1))
	for i := range 36 {
		noise := make([]byte, 750)
		random.Read(noise)
		alarm, kind := []string{"device_battery", "urgent_low", "urgent_low"}[i%3], []string{db.AlarmStarted, db.AlarmPushed, db.AlarmStarted}[i%3]
		require.NoError(t, db.RecordAlarmEvent(ctx, q, sitedb.CreateAlarmEventParams{IdentityID: 1, AlarmType: alarm, Kind: kind,
			OccurredAt: day.Add(time.Duration(i) * time.Minute).UnixMilli()}, map[string]string{"noise": hex.EncodeToString(noise)}))
	}
	_, err := controlDB.PackageSite(ctx, site.SiteDB.Subdomain)
	require.NoError(t, err)
	row, err := q.GetColdDay(ctx, sitedb.GetColdDayParams{Kind: retention.AlarmEventsKind, Date: day.Format(time.DateOnly)})
	require.NoError(t, err)
	require.LessOrEqual(t, len(row.Body), 16384)
	_, packed, err := retention.ReadEvents(row.Body)
	require.NoError(t, err)
	require.Positive(t, packed.Dropped)
	require.Len(t, packed.Events, 36-packed.Dropped)

	kept, last := map[string]int{}, map[string]float64{}
	for _, event := range packed.Events {
		name := fmt.Sprint(event["alarm_type"], " ", event["kind"])
		kept[name]++
		require.Greater(t, event["occurred_at"].(float64), last["any"], "the day's order")
		last[name], last["any"] = event["occurred_at"].(float64), event["occurred_at"].(float64)
	}
	// Every urgent low is kept, then the oldest of the device battery's, and no push
	require.Equal(t, 12, kept["urgent_low started"])
	require.Zero(t, kept["urgent_low pushed"])
	require.Positive(t, kept["device_battery started"])
	require.Less(t, kept["device_battery started"], 12)
	require.Equal(t, float64(day.Add(time.Duration(3*(kept["device_battery started"]-1))*time.Minute).UnixMilli()), last["device_battery started"])
}

// A snooze of some of an identity's alarms writes one snoozed event for each, now, with when the snooze ends
func TestRecordAlarmSnoozes(t *testing.T) {
	_, _, site := testutils.NewControlDBWithSite(t)
	ctx, q := t.Context(), site.SiteDB.Queries()
	before := time.Now().UnixMilli()
	until := time.Now().Add(30 * time.Minute).UnixMilli()
	db.RecordAlarmSnoozes(ctx, q, 7, []string{"urgent_low", "low"}, until)
	db.RecordAlarmSnoozes(ctx, q, 8, nil, until)
	events, err := db.AlarmEvents(ctx, q, before, time.Now().UnixMilli()+1, nil, 100)
	require.NoError(t, err)
	require.Len(t, events, 2)
	snoozed := []string{}
	for _, event := range events {
		require.Equal(t, int64(7), event.IdentityID)
		require.Equal(t, db.AlarmSnoozed, event.Kind)
		require.Equal(t, until, *event.UntilAt)
		require.Nil(t, event.DetailsJson)
		require.GreaterOrEqual(t, event.OccurredAt, before)
		snoozed = append(snoozed, event.AlarmType)
	}
	require.ElementsMatch(t, []string{"urgent_low", "low"}, snoozed)
}
