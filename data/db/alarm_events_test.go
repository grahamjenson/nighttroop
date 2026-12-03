package db_test

import (
	"database/sql"
	"encoding/hex"
	"fmt"
	"math/rand"
	"slices"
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
	record := func(at time.Time, identity int64, alarm, kind string, lasted time.Duration, details any) {
		event := sitedb.CreateAlarmEventParams{IdentityID: identity, AlarmType: alarm, Kind: kind, OccurredAt: at.UnixMilli()}
		if lasted > 0 {
			event.DurationMs = new(lasted.Milliseconds())
		}
		require.NoError(t, db.RecordAlarmEvent(ctx, q, event, details))
	}
	why := db.AlarmDetails{Rule: "last(glucose) < $urgent_low", Vars: map[string]any{"urgent_low": 56.0}}
	record(old.Add(time.Hour), 1, "urgent_low", db.AlarmActive, 2*time.Hour, why)
	record(old.Add(time.Hour+time.Second), 1, "urgent_low", db.AlarmPushed, 0, map[string]any{"device": "phone"})
	record(old.Add(time.Hour+time.Minute), 1, "urgent_low", db.AlarmSnoozed, 59*time.Minute, nil)
	record(old.Add(3*time.Hour), 1, "urgent_low", db.AlarmPushed, 0, nil)
	record(old.Add(4*time.Hour), 2, "high", db.AlarmActive, 3*24*time.Hour, nil)
	record(recent.Add(time.Hour), 2, "high", db.AlarmSnoozed, time.Hour, nil)
	record(today.Add(time.Minute), 1, "no_data", db.AlarmActive, 0, nil)

	// read is the alarm events of the 10 days to now, of an identity or of all, without when each was written, which a
	// cold day does not keep
	read := func(identity *int64, limit int) []sitedb.AlarmEvent {
		events, err := db.AlarmEvents(ctx, q, today.AddDate(0, 0, -10).UnixMilli(), time.Now().UnixMilli()+1, identity, limit)
		require.NoError(t, err)
		var read []sitedb.AlarmEvent
		for _, event := range events {
			read = append(read, *event)
			read[len(read)-1].UpdatedAt = 0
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
	require.Equal(t, []any{"no_data", db.AlarmActive, "urgent_low", db.AlarmActive}, []any{before[0].AlarmType, before[0].Kind, before[6].AlarmType, before[6].Kind})
	require.JSONEq(t, `{"rule":"last(glucose) < $urgent_low","vars":{"urgent_low":56}}`, *before[6].DetailsJson)
	require.Equal(t, []any{new(int64(3540000)), (*int64)(nil), (*int64)(nil)}, []any{before[4].DurationMs, before[5].DurationMs, before[0].DurationMs},
		"a snooze has how long it lasted, and a push and an alarm still active have not")
	packageSite()

	// The day 8 days ago is in its own cold day, the oldest first, and its rows are deleted. The day 5 days ago is
	// packaged too, and keeps its row, as today's event does, which is not packaged yet. An alarm is of the day it
	// started in, though it lasted 3 days.
	require.Equal(t, []string{"no_data alarm", "high snoozed"}, rows())
	day, err := cold(retention.AlarmEventsKind, old)
	require.NoError(t, err)
	require.Len(t, day.Events, 5)
	require.Equal(t, map[string]any{"k": "alarm_events", "id": before[4].ID, "occurred_at": float64(old.Add(time.Hour + time.Minute).UnixMilli()), "identity_id": 1.0,
		"alarm_type": "urgent_low", "kind": db.AlarmSnoozed, "duration_ms": 3540000.0}, day.Events[2])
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
	require.Equal(t, []string{"no_data alarm", "high snoozed"}, rows())
	require.Equal(t, before, read(nil, 100))

	// A site with fewer hot days than 7 keeps its alarm events as rows for only those
	cfg.RetentionHotDays = 3
	packageSite()
	require.Equal(t, []string{"no_data alarm"}, rows())
	require.Equal(t, before, read(nil, 100))
}

// A day with more alarm events than a cold day holds keeps the most important, and says how many it does not have:
// the pushes go first, then the events of the quieter alarms, the newest of them first. A snooze is as important as
// its alarm.
func TestADayOfTooManyAlarmEventsKeepsTheMostImportant(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, q := t.Context(), site.SiteDB.Queries()
	day := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -2)
	// 36 events, each with details that do not compress to less than about 750 bytes, so about 20 fit in 16 KB
	random := rand.New(rand.NewSource(1))
	for i := range 36 {
		noise := make([]byte, 750)
		random.Read(noise)
		alarm, kind := []string{"device_battery", "urgent_low", "urgent_low"}[i%3], []string{db.AlarmActive, db.AlarmPushed, db.AlarmSnoozed}[i%3]
		event := sitedb.CreateAlarmEventParams{IdentityID: 1, AlarmType: alarm, Kind: kind, OccurredAt: day.Add(time.Duration(i) * time.Minute).UnixMilli()}
		if kind != db.AlarmPushed {
			event.DurationMs = new(int64(60000))
		}
		require.NoError(t, db.RecordAlarmEvent(ctx, q, event, map[string]string{"noise": hex.EncodeToString(noise)}))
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
	require.Equal(t, 12, kept["urgent_low snoozed"])
	require.Zero(t, kept["urgent_low pushed"])
	require.Positive(t, kept["device_battery alarm"])
	require.Less(t, kept["device_battery alarm"], 12)
	require.Equal(t, float64(day.Add(time.Duration(3*(kept["device_battery alarm"]-1))*time.Minute).UnixMilli()), last["device_battery alarm"])
}

// A snooze of some of an identity's alarms writes one snoozed event for each, from now for as long as the snooze is.
// A snooze of an alarm during another takes its place, so the one before ends when it is made: no other identity's,
// no other alarm's, and none that ended before.
func TestRecordAlarmSnoozes(t *testing.T) {
	_, _, site := testutils.NewControlDBWithSite(t)
	ctx, q := t.Context(), site.SiteDB.Queries()
	before := time.Now().UnixMilli()
	// A snooze of the urgent low that ended an hour ago, and one of another identity that has not
	ended := sitedb.CreateAlarmEventParams{IdentityID: 7, AlarmType: "urgent_low", Kind: db.AlarmSnoozed, OccurredAt: before - 7200000, DurationMs: new(int64(3600000))}
	require.NoError(t, db.RecordAlarmEvent(ctx, q, ended, nil))
	db.RecordAlarmSnoozes(ctx, q, 9, []string{"urgent_low"}, before+3600000)

	until := time.Now().Add(30 * time.Minute).UnixMilli()
	db.RecordAlarmSnoozes(ctx, q, 7, []string{"urgent_low", "low"}, until)
	db.RecordAlarmSnoozes(ctx, q, 8, nil, until)
	snoozes := func() map[string][]*sitedb.AlarmEvent {
		events, err := db.AlarmEvents(ctx, q, before, time.Now().UnixMilli()+1, new(int64(7)), 100)
		require.NoError(t, err)
		byAlarm := map[string][]*sitedb.AlarmEvent{}
		for _, event := range slices.Backward(events) {
			require.Equal(t, []any{int64(7), db.AlarmSnoozed, (*string)(nil)}, []any{event.IdentityID, event.Kind, event.DetailsJson})
			require.GreaterOrEqual(t, event.OccurredAt, before)
			byAlarm[event.AlarmType] = append(byAlarm[event.AlarmType], event)
		}
		return byAlarm
	}
	first := snoozes()
	require.Len(t, first, 2)
	for _, alarm := range []string{"urgent_low", "low"} {
		require.Len(t, first[alarm], 1)
		require.Equal(t, until, first[alarm][0].OccurredAt+*first[alarm][0].DurationMs, "it ends when the snooze does")
	}

	// The low is snoozed again, for 10 minutes: its first snooze ends as the second starts, and the urgent low's stays
	time.Sleep(2 * time.Millisecond)
	db.RecordAlarmSnoozes(ctx, q, 7, []string{"low"}, time.Now().Add(10*time.Minute).UnixMilli())
	second := snoozes()
	require.Len(t, second["low"], 2)
	require.Equal(t, second["low"][1].OccurredAt, second["low"][0].OccurredAt+*second["low"][0].DurationMs)
	require.Greater(t, second["low"][1].OccurredAt, second["low"][0].OccurredAt)
	require.InDelta(t, 600000, *second["low"][1].DurationMs, 1000)
	require.Equal(t, first["urgent_low"][0].DurationMs, second["urgent_low"][0].DurationMs)
	all, err := db.AlarmEvents(ctx, q, 0, time.Now().UnixMilli()+1, nil, 100)
	require.NoError(t, err)
	require.Len(t, all, 5)
	// The snooze that had ended, and another identity's, are as they were
	for _, event := range all {
		if event.IdentityID == 9 {
			require.Equal(t, before+3600000, event.OccurredAt+*event.DurationMs)
		} else if event.OccurredAt < before {
			require.Equal(t, int64(3600000), *event.DurationMs)
		}
	}
}

// An alarm still active is a row however old it is, and is in its day's cold day as open. Once it is closed its day is
// packaged again, with what the day's cold day has of the rows already deleted, and its row is then deleted.
func TestAnOpenAlarmIsARowUntilItIsClosed(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, q := t.Context(), site.SiteDB.Queries()
	old := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -30)
	started := old.Add(2 * time.Hour).UnixMilli()
	record := func(at int64, kind string, duration *int64) {
		require.NoError(t, db.RecordAlarmEvent(ctx, q, sitedb.CreateAlarmEventParams{IdentityID: 1, AlarmType: "no_data", Kind: kind, OccurredAt: at, DurationMs: duration}, nil))
	}
	record(old.Add(time.Hour).UnixMilli(), db.AlarmActive, new(int64(60000)))
	record(started, db.AlarmActive, nil)
	record(started+1000, db.AlarmPushed, nil)
	record(started+2000, db.AlarmSnoozed, new(int64(1800000)))
	state := func() (rows []string, cold []string) {
		all, err := q.AlarmEventsOfRange(ctx, sitedb.AlarmEventsOfRangeParams{To: time.Now().UnixMilli(), Limit: 100})
		require.NoError(t, err)
		for _, row := range slices.Backward(all) {
			rows = append(rows, fmt.Sprint(row.Kind, " ", row.DurationMs != nil))
		}
		day, err := q.GetColdDay(ctx, sitedb.GetColdDayParams{Kind: retention.AlarmEventsKind, Date: old.Format(time.DateOnly)})
		require.NoError(t, err)
		_, packed, err := retention.ReadEvents(day.Body)
		require.NoError(t, err)
		for _, event := range packed.Events {
			cold = append(cold, fmt.Sprint(event["kind"], " ", event["duration_ms"]))
		}
		return rows, cold
	}
	packageSite := func() {
		time.Sleep(2 * time.Millisecond)
		_, err := controlDB.PackageSite(ctx, site.SiteDB.Subdomain)
		require.NoError(t, err)
	}
	day := []string{"alarm 60000", "alarm <nil>", "pushed <nil>", "snoozed 1.8e+06"}

	// Packaged, and packaged again: the day's other rows are deleted, and the open alarm of 30 days ago is still a row
	for range 2 {
		packageSite()
		rows, cold := state()
		require.Equal(t, []string{"alarm false"}, rows)
		require.Equal(t, day, cold)
	}
	events, err := db.AlarmEvents(ctx, q, old.UnixMilli(), time.Now().UnixMilli(), nil, 100)
	require.NoError(t, err)
	require.Len(t, events, 4, "the open alarm is read once, though it is a row and in its cold day")

	// It is closed, as the alarm check does: the day is packaged again with it closed and its other events kept, and
	// only then is the row deleted
	time.Sleep(2 * time.Millisecond)
	closed, err := q.CloseAlarmEvents(ctx, sitedb.CloseAlarmEventsParams{IdentityID: 1, AlarmType: "no_data", OccurredAt: &started, EndedAt: started + 86400000})
	require.NoError(t, err)
	require.Equal(t, int64(1), closed)
	rows, cold := state()
	require.Equal(t, []string{"alarm true"}, rows)
	require.Equal(t, day, cold)
	packageSite()
	rows, cold = state()
	require.Empty(t, rows)
	require.Equal(t, []string{"alarm 60000", "alarm 8.64e+07", "pushed <nil>", "snoozed 1.8e+06"}, cold)
	events, err = db.AlarmEvents(ctx, q, old.UnixMilli(), time.Now().UnixMilli(), nil, 100)
	require.NoError(t, err)
	require.Len(t, events, 4)
	require.Equal(t, []any{db.AlarmActive, int64(86400000)}, []any{events[2].Kind, *events[2].DurationMs})
}

// A cold day packaged before alarm events had durations has kinds that are no longer written: a read leaves them out
func TestAlarmEventsOfAKindNoLongerWrittenAreNotRead(t *testing.T) {
	_, _, site := testutils.NewControlDBWithSite(t)
	ctx, q := t.Context(), site.SiteDB.Queries()
	day := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -20)
	at := float64(day.Add(time.Hour).UnixMilli())
	body, err := retention.PackEvents(retention.EventsDay{Events: []map[string]any{
		{"k": "alarm_events", "id": "a", "occurred_at": at, "identity_id": 1.0, "alarm_type": "low", "kind": "started"},
		{"k": "alarm_events", "id": "b", "occurred_at": at + 1, "identity_id": 1.0, "alarm_type": "low", "kind": "snoozed", "until_at": at + 1000},
		{"k": "alarm_events", "id": "c", "occurred_at": at + 2, "identity_id": 1.0, "alarm_type": "low", "kind": "pushed"},
		{"k": "alarm_events", "id": "d", "occurred_at": at + 3, "identity_id": 1.0, "alarm_type": "low", "kind": "cleared"}}})
	require.NoError(t, err)
	require.NoError(t, q.UpsertColdDay(ctx, sitedb.UpsertColdDayParams{Kind: retention.AlarmEventsKind, Date: day.Format(time.DateOnly), Body: body}))
	events, err := db.AlarmEvents(ctx, q, day.UnixMilli(), time.Now().UnixMilli(), nil, 100)
	require.NoError(t, err)
	require.Len(t, events, 2)
	require.Equal(t, []any{"c", db.AlarmPushed, "b", db.AlarmSnoozed, (*int64)(nil)}, []any{events[0].ID, events[0].Kind, events[1].ID, events[1].Kind, events[1].DurationMs})
}
