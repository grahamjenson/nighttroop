package db_test

import (
	"encoding/hex"
	"fmt"
	"math/rand"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/retention"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/testutils"
)

// transition is an alarm transition to write, and when it ended, if it did
type transition struct {
	at       time.Time
	identity int64
	alarm    string
	state    string
	reason   string
	ended    time.Time
	details  *string
}

func writeTransitions(t *testing.T, q *sitedb.Queries, all ...transition) {
	for i, tr := range all {
		id := fmt.Sprint("t", i)
		require.NoError(t, q.CreateAlarmTransition(t.Context(), sitedb.CreateAlarmTransitionParams{ID: id, IdentityID: tr.identity,
			AlarmType: tr.alarm, State: tr.state, Reason: tr.reason, DetailsJson: tr.details, OccurredAt: tr.at.UnixMilli()}))
		if !tr.ended.IsZero() {
			_, err := q.EndAlarmTransition(t.Context(), sitedb.EndAlarmTransitionParams{ID: id, EndedAt: tr.ended.UnixMilli()})
			require.NoError(t, err)
		}
	}
}

// Transitions are rows for 7 days, or for the site's hot days when they are fewer. A day that ended is packaged into
// its own cold day of each table, and its rows are deleted once they are that old, but for an open one, which stays a
// row until it ends. A read of a time range gives the same transitions before and after, each once, the newest first,
// of the site or of one identity.
func TestPackagingTransitions(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	hotDays := cfg.RetentionHotDays
	t.Cleanup(func() { cfg.RetentionHotDays = hotDays })
	ctx, q := t.Context(), site.SiteDB.Queries()
	today := time.Now().UTC().Truncate(24 * time.Hour)
	old, recent := today.AddDate(0, 0, -8), today.AddDate(0, 0, -5)
	writeTransitions(t, q,
		transition{at: old.Add(time.Hour), identity: 1, alarm: "urgent_low", state: "alerting", reason: "rule", ended: old.Add(65 * time.Minute),
			details: new(`{"rule":"last(glucose) < $urgent_low","vars":{"urgent_low":56}}`)},
		transition{at: old.Add(65 * time.Minute), identity: 1, alarm: "urgent_low", state: "snoozed", reason: "snooze", ended: old.Add(3 * time.Hour)},
		transition{at: old.Add(3 * time.Hour), identity: 1, alarm: "urgent_low", state: "inactive", reason: "rule", ended: old.Add(4 * time.Hour)},
		transition{at: old.Add(4 * time.Hour), identity: 2, alarm: "high", state: "alerting", reason: "rule", ended: recent.Add(time.Hour)},
		transition{at: old.Add(5 * time.Hour), identity: 3, alarm: "low", state: "inactive", reason: "rule"},
		transition{at: recent.Add(time.Hour), identity: 2, alarm: "high", state: "alerting", reason: "repeat", ended: recent.Add(2 * time.Hour)},
		transition{at: recent.Add(2 * time.Hour), identity: 2, alarm: "high", state: "inactive", reason: "rule"},
		transition{at: today.Add(time.Minute), identity: 1, alarm: "no_data", state: "alerting", reason: "rule"})
	require.NoError(t, q.CreateSnoozeTransition(ctx, sitedb.CreateSnoozeTransitionParams{ID: "s0", IdentityID: 1, AlarmType: "urgent_low",
		State: "snoozed", Reason: "site", Until: new(old.Add(3 * time.Hour).UnixMilli()), OccurredAt: old.Add(65 * time.Minute).UnixMilli()}))
	_, err := q.EndSnoozeTransition(ctx, sitedb.EndSnoozeTransitionParams{ID: "s0", EndedAt: old.Add(3 * time.Hour).UnixMilli()})
	require.NoError(t, err)
	require.NoError(t, q.CreateSnoozeTransition(ctx, sitedb.CreateSnoozeTransitionParams{ID: "s1", IdentityID: 1, AlarmType: "urgent_low",
		State: "awake", Reason: "expired", OccurredAt: old.Add(3 * time.Hour).UnixMilli()}))

	// read is the alarm transitions of the 10 days to now, of an identity or of all, without when each was written,
	// which a cold day does not keep
	read := func(identity *int64, limit int) []sitedb.AlarmTransition {
		rows, err := db.AlarmTransitions(ctx, q, today.AddDate(0, 0, -10).UnixMilli(), time.Now().UnixMilli()+1, identity, limit)
		require.NoError(t, err)
		var read []sitedb.AlarmTransition
		for _, row := range rows {
			read = append(read, *row)
			read[len(read)-1].UpdatedAt = 0
		}
		return read
	}
	readSnoozes := func() []string {
		rows, err := db.SnoozeTransitions(ctx, q, today.AddDate(0, 0, -10).UnixMilli(), time.Now().UnixMilli()+1, nil, 100)
		require.NoError(t, err)
		var read []string
		for _, row := range rows {
			read = append(read, row.ID+" "+row.State)
		}
		return read
	}
	rows := func() []string {
		rows, err := q.AlarmTransitionsOfRange(ctx, sitedb.AlarmTransitionsOfRangeParams{To: time.Now().UnixMilli() + 1, Limit: 100})
		require.NoError(t, err)
		var ids []string
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		return ids
	}
	cold := func(kind string, of time.Time) []string {
		row, err := q.GetColdDay(ctx, sitedb.GetColdDayParams{Kind: kind, Date: of.Format(time.DateOnly)})
		require.NoError(t, err)
		_, day, err := retention.ReadEvents(row.Body)
		require.NoError(t, err)
		var ids []string
		for _, event := range day.Events {
			ids = append(ids, fmt.Sprint(event["id"]))
		}
		return ids
	}
	packageSite := func() {
		_, err := controlDB.PackageSite(ctx, site.SiteDB.Subdomain)
		require.NoError(t, err)
	}

	before := read(nil, 100)
	require.Len(t, before, 8)
	require.Equal(t, []any{"no_data", "alerting", "urgent_low", "alerting"}, []any{before[0].AlarmType, before[0].State, before[7].AlarmType, before[7].State})
	snoozesBefore := readSnoozes()
	require.Equal(t, []string{"s1 awake", "s0 snoozed"}, snoozesBefore)
	packageSite()

	// The day 8 days ago is in its own cold days, the oldest first, and its rows are deleted but the open one. The day
	// 5 days ago is packaged too, and keeps its rows, as today's does, which is not packaged yet. A transition is of the
	// day it occurred in, though it lasted 5 days.
	require.Equal(t, []string{"t7", "t6", "t5", "t4"}, rows())
	require.Equal(t, []string{"t0", "t1", "t2", "t3", "t4"}, cold(retention.AlarmTransitionsKind, old))
	require.Equal(t, []string{"t5", "t6"}, cold(retention.AlarmTransitionsKind, recent))
	require.Equal(t, []string{"s0", "s1"}, cold(retention.SnoozeTransitionsKind, old))

	// A read gives what it gave before: the cold days' transitions as rows, and each that is both once
	require.Equal(t, before, read(nil, 100))
	require.Equal(t, before[:3], read(nil, 3))
	require.Equal(t, []sitedb.AlarmTransition{before[1], before[2], before[4]}, read(new(int64(2)), 100))
	require.Equal(t, snoozesBefore, readSnoozes())

	// Packaged again, nothing changes
	packageSite()
	require.Equal(t, []string{"t7", "t6", "t5", "t4"}, rows())
	require.Equal(t, before, read(nil, 100))

	// A site with fewer hot days than 7 keeps its transitions as rows for only those, but the open ones
	cfg.RetentionHotDays = 3
	packageSite()
	require.Equal(t, []string{"t7", "t6", "t4"}, rows())
	require.Equal(t, before, read(nil, 100))
}

// A day with more transitions than a cold day holds keeps the most important, and says how many it does not have: the
// repeats go first, then the transitions of the quieter alarms, the newest of them first
func TestADayOfTooManyTransitionsKeepsTheMostImportant(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, q := t.Context(), site.SiteDB.Queries()
	day := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -2)
	// 36 transitions, each with details that do not compress to less than about 750 bytes, so about 20 fit in 16 KB
	random := rand.New(rand.NewSource(1))
	var all []transition
	for i := range 36 {
		noise := make([]byte, 750)
		random.Read(noise)
		all = append(all, transition{at: day.Add(time.Duration(i) * time.Minute), identity: 1, alarm: []string{"device_battery", "urgent_low", "urgent_low"}[i%3],
			state: "alerting", reason: []string{"rule", "repeat", "rule"}[i%3], ended: day.Add(time.Duration(i+1) * time.Minute),
			details: new(fmt.Sprintf(`{"noise":"%s"}`, hex.EncodeToString(noise)))})
	}
	writeTransitions(t, q, all...)
	_, err := controlDB.PackageSite(ctx, site.SiteDB.Subdomain)
	require.NoError(t, err)
	row, err := q.GetColdDay(ctx, sitedb.GetColdDayParams{Kind: retention.AlarmTransitionsKind, Date: day.Format(time.DateOnly)})
	require.NoError(t, err)
	require.LessOrEqual(t, len(row.Body), 16384)
	_, packed, err := retention.ReadEvents(row.Body)
	require.NoError(t, err)
	require.Positive(t, packed.Dropped)
	require.Len(t, packed.Events, 36-packed.Dropped)

	kept, last := map[string]int{}, map[string]float64{}
	for _, event := range packed.Events {
		name := fmt.Sprint(event["alarm_type"], " ", event["reason"])
		kept[name]++
		require.Greater(t, event["occurred_at"].(float64), last["any"], "the day's order")
		last[name], last["any"] = event["occurred_at"].(float64), event["occurred_at"].(float64)
	}
	// Every urgent low start is kept, then the oldest of the device battery's, and no repeat
	require.Equal(t, 12, kept["urgent_low rule"])
	require.Zero(t, kept["urgent_low repeat"])
	require.Positive(t, kept["device_battery rule"])
	require.Less(t, kept["device_battery rule"], 12)
	require.Equal(t, float64(day.Add(time.Duration(3*(kept["device_battery rule"]-1))*time.Minute).UnixMilli()), last["device_battery rule"])
}

// A snooze of some of an identity's alarms moves each snooze machine to snoozed, from now to its until, for at most a
// day. A new snooze takes the place of one not ended, which then ends: no other identity's and no other alarm's. An
// alarm the code does not know, and a reason that is not a person's, are refused, and write nothing.
func TestSnoozeAlarms(t *testing.T) {
	_, _, site := testutils.NewControlDBWithSite(t)
	ctx, q := t.Context(), site.SiteDB.Queries()
	now := time.Now().UnixMilli()
	snooze := func(identity int64, types []alarms.Type, at, until int64, reason alarms.Reason) ([]*sitedb.Snooze, error) {
		var rows []*sitedb.Snooze
		err := site.SiteDB.Write(ctx, func(q *sitedb.Queries) (err error) {
			rows, err = db.SnoozeAlarms(ctx, q, identity, types, at, until, reason)
			return err
		})
		return rows, err
	}
	transitions := func(identity int64) []string {
		rows, err := db.SnoozeTransitions(ctx, q, 0, now+time.Hour.Milliseconds(), &identity, 100)
		require.NoError(t, err)
		var all []string
		for _, row := range rows {
			ended := "open"
			if row.EndedAt != nil {
				ended = fmt.Sprint("ended ", (*row.EndedAt-now)/1000)
			}
			all = append(all, fmt.Sprint(row.AlarmType, " ", row.State, " ", row.Reason, " at ", (row.OccurredAt-now)/1000, " until ", (*row.Until-now)/1000, " ", ended))
		}
		return all
	}

	written, err := snooze(7, []alarms.Type{alarms.UrgentLow, alarms.Low}, now, now+1800000, alarms.BySite)
	require.NoError(t, err)
	require.Len(t, written, 2)
	_, err = snooze(9, []alarms.Type{alarms.Low}, now, now+1800000, alarms.ByNightscout)
	require.NoError(t, err)
	_, err = snooze(7, []alarms.Type{alarms.Low}, now+60000, now+48*3600000, alarms.ByNightscout)
	require.NoError(t, err)
	require.Equal(t, []string{"low snoozed nightscout at 60 until 86460 open", "low snoozed site at 0 until 1800 ended 60",
		"urgent_low snoozed site at 0 until 1800 open"}, transitions(7))
	require.Equal(t, []string{"low snoozed nightscout at 0 until 1800 open"}, transitions(9))

	_, err = snooze(7, []alarms.Type{alarms.Low, "ketones"}, now+120000, now+1800000, alarms.BySite)
	require.ErrorContains(t, err, `"ketones"`)
	_, err = snooze(7, []alarms.Type{alarms.Low}, now+120000, now+1800000, alarms.Expired)
	require.Error(t, err)
	require.Len(t, transitions(7), 3, "nothing was written")
}

// The site DB takes any alarm type, so a machine of one the code does not know, as a later version of the server could
// write, is not read: no check steps it
func TestAMachineOfAnAlarmTheCodeDoesNotKnowIsNotRead(t *testing.T) {
	_, _, site := testutils.NewControlDBWithSite(t)
	ctx, q := t.Context(), site.SiteDB.Queries()
	for _, alarm := range []string{"low", "ketones"} {
		require.NoError(t, q.UpsertAlarm(ctx, sitedb.UpsertAlarmParams{IdentityID: 1, AlarmType: alarm, State: "alerting", TransitionID: alarm, Since: 1, ActiveSince: 1}))
		require.NoError(t, q.UpsertSnooze(ctx, sitedb.UpsertSnoozeParams{IdentityID: 1, AlarmType: alarm, State: "snoozed", TransitionID: alarm, Since: 1, Until: 2}))
	}
	machines, err := db.ReadMachines(ctx, q)
	require.NoError(t, err)
	require.Equal(t, alarms.Machines{Alarms: map[alarms.Type]alarms.AlarmMachine{alarms.Low: {State: alarms.Alerting, Since: 1, ActiveSince: 1}},
		Snoozes: map[alarms.Type]alarms.SnoozeMachine{alarms.Low: {State: alarms.Asleep, Since: 1, Until: 2}}}, machines.Of(1))
}
