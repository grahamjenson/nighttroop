package db_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/alarmsdb"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/testutils"
)

// transition is a site's alarm transition to write, and when it ended, if it did
type transition struct {
	id    string
	site  string
	at    time.Time
	ended time.Time
}

func writeTransitions(t *testing.T, q *alarmsdb.Queries, all ...transition) {
	for _, tr := range all {
		require.NoError(t, q.CreateAlarmTransition(t.Context(), alarmsdb.CreateAlarmTransitionParams{ID: tr.id, SiteID: tr.site, IdentityID: 1,
			AlarmType: "low", State: "alerting", Reason: "rule", OccurredAt: tr.at.UnixMilli()}))
		require.NoError(t, q.CreateSnoozeTransition(t.Context(), alarmsdb.CreateSnoozeTransitionParams{ID: tr.id, SiteID: tr.site, IdentityID: 1,
			AlarmType: "low", State: "snoozed", Reason: "site", OccurredAt: tr.at.UnixMilli()}))
		if !tr.ended.IsZero() {
			_, err := q.EndAlarmTransition(t.Context(), alarmsdb.EndAlarmTransitionParams{ID: tr.id, SiteID: tr.site, EndedAt: tr.ended.UnixMilli()})
			require.NoError(t, err)
			_, err = q.EndSnoozeTransition(t.Context(), alarmsdb.EndSnoozeTransitionParams{ID: tr.id, SiteID: tr.site, EndedAt: tr.ended.UnixMilli()})
			require.NoError(t, err)
		}
	}
}

// transitionIDs are the IDs of a site's alarm and snooze transitions, the newest first
func transitionIDs(t *testing.T, q *alarmsdb.Queries, site string) []string {
	alarmRows, err := db.AlarmTransitions(t.Context(), q, site, 0, time.Now().UnixMilli()+1, nil, 100)
	require.NoError(t, err)
	snoozeRows, err := db.SnoozeTransitions(t.Context(), q, site, 0, time.Now().UnixMilli()+1, nil, 100)
	require.NoError(t, err)
	var ids []string
	for _, row := range alarmRows {
		ids = append(ids, "alarm "+row.ID)
	}
	for _, row := range snoozeRows {
		ids = append(ids, "snooze "+row.ID)
	}
	return ids
}

// The trim deletes the closed transitions of every site that started more than 90 days ago. An open one is its
// machine's state, so it is kept however old it is.
func TestTrimAlarmTransitions(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	q, now := controlDB.Alarms.Queries, time.Now()
	old, recent := now.AddDate(0, 0, -db.TransitionDays).Add(-time.Hour), now.AddDate(0, 0, -db.TransitionDays).Add(time.Hour)
	writeTransitions(t, q,
		transition{id: "old", site: "a", at: old, ended: old.Add(time.Minute)},
		transition{id: "open", site: "a", at: old},
		transition{id: "recent", site: "a", at: recent, ended: recent.Add(time.Minute)},
		transition{id: "other", site: "b", at: old, ended: old.Add(time.Minute)})

	deleted, err := controlDB.TrimAlarmTransitions(t.Context(), now)
	require.NoError(t, err)
	require.EqualValues(t, 4, deleted, "the closed old alarm and snooze transitions of both sites")
	require.Equal(t, []string{"alarm recent", "alarm open", "snooze recent", "snooze open"}, transitionIDs(t, q, "a"))
	require.Empty(t, transitionIDs(t, q, "b"))
}

// Each site's machines and transitions are its own: a read gives none of another site's, and a site that is deleted
// has its own deleted
func TestAlarmsAreOfOneSite(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	q, siteID, now := controlDB.Alarms.Queries, site.SiteDB.Subdomain, time.Now()
	writeTransitions(t, q, transition{id: "mine", site: siteID, at: now}, transition{id: "theirs", site: "other", at: now})
	for _, of := range []string{siteID, "other"} {
		require.NoError(t, q.UpsertAlarm(t.Context(), alarmsdb.UpsertAlarmParams{SiteID: of, IdentityID: 1, AlarmType: "low", State: "alerting", TransitionID: "t"}))
		require.NoError(t, q.UpsertSnooze(t.Context(), alarmsdb.UpsertSnoozeParams{SiteID: of, IdentityID: 1, AlarmType: "low", State: "snoozed", TransitionID: "t"}))
	}
	require.Equal(t, []string{"alarm mine", "snooze mine"}, transitionIDs(t, q, siteID))
	machines, err := db.ReadMachines(t.Context(), q, siteID)
	require.NoError(t, err)
	require.Len(t, machines.Alarms, 1)
	require.Equal(t, siteID, machines.Alarms[1][alarms.Low].SiteID)

	_, err = controlDB.DeleteSites(t.Context(), []string{siteID})
	require.NoError(t, err)
	require.Empty(t, transitionIDs(t, q, siteID))
	machines, err = db.ReadMachines(t.Context(), q, siteID)
	require.NoError(t, err)
	require.Empty(t, machines.Alarms)
	require.Empty(t, machines.Snoozes)
	require.Equal(t, []string{"alarm theirs", "snooze theirs"}, transitionIDs(t, q, "other"))
	sites, err := q.SitesWithMachinesOn(t.Context())
	require.NoError(t, err)
	require.Equal(t, []string{"other"}, sites)
}

// A snooze of some of an identity's alarms moves each snooze machine to snoozed, from now to its until, for at most a
// day. A new snooze takes the place of one not ended, which then ends: no other identity's and no other alarm's. An
// alarm the code does not know, and a reason that is not a person's, are refused, and write nothing.
func TestSnoozeAlarms(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, q, siteID := t.Context(), controlDB.Alarms.Queries, site.SiteDB.Subdomain
	now := time.Now().UnixMilli()
	snooze := func(identity int64, types []alarms.Type, at, until int64, reason alarms.Reason) ([]*alarmsdb.Snooze, error) {
		var rows []*alarmsdb.Snooze
		err := controlDB.WriteAlarms(ctx, func(q *alarmsdb.Queries) (err error) {
			rows, err = db.SnoozeAlarms(ctx, q, siteID, identity, types, at, until, reason)
			return err
		})
		return rows, err
	}
	transitions := func(identity int64) []string {
		rows, err := db.SnoozeTransitions(ctx, q, siteID, 0, now+time.Hour.Milliseconds(), &identity, 100)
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
	// Two transitions of the same time are in no set order
	require.ElementsMatch(t, []string{"low snoozed nightscout at 60 until 86460 open", "low snoozed site at 0 until 1800 ended 60",
		"urgent_low snoozed site at 0 until 1800 open"}, transitions(7))
	require.Equal(t, []string{"low snoozed nightscout at 0 until 1800 open"}, transitions(9))

	_, err = snooze(7, []alarms.Type{alarms.Low, "ketones"}, now+120000, now+1800000, alarms.BySite)
	require.ErrorContains(t, err, `"ketones"`)
	_, err = snooze(7, []alarms.Type{alarms.Low}, now+120000, now+1800000, alarms.Expired)
	require.Error(t, err)
	require.Len(t, transitions(7), 3, "nothing was written")
}

// The alarms DB takes any alarm type, so a machine of one the code does not know, as a later version of the server
// could write, is not read: no check steps it
func TestAMachineOfAnAlarmTheCodeDoesNotKnowIsNotRead(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx, q := t.Context(), controlDB.Alarms.Queries
	for _, alarm := range []string{"low", "ketones"} {
		require.NoError(t, q.UpsertAlarm(ctx, alarmsdb.UpsertAlarmParams{SiteID: "a", IdentityID: 1, AlarmType: alarm, State: "alerting", TransitionID: alarm, Since: 1, ActiveSince: 1}))
		require.NoError(t, q.UpsertSnooze(ctx, alarmsdb.UpsertSnoozeParams{SiteID: "a", IdentityID: 1, AlarmType: alarm, State: "snoozed", TransitionID: alarm, Since: 1, Until: 2}))
	}
	machines, err := db.ReadMachines(ctx, q, "a")
	require.NoError(t, err)
	require.Equal(t, alarms.Machines{Alarms: map[alarms.Type]alarms.AlarmMachine{alarms.Low: {State: alarms.Alerting, Since: 1, ActiveSince: 1}},
		Snoozes: map[alarms.Type]alarms.SnoozeMachine{alarms.Low: {State: alarms.Asleep, Since: 1, Until: 2}}}, machines.Of(1))
}

// An alarm in a state the code does not know is not in the identity's alarms: a check steps it as inactive
func TestAnAlarmInAStateTheCodeDoesNotKnowIsInactive(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx, q := t.Context(), controlDB.Alarms.Queries
	for alarm, state := range map[string]string{"low": "muted", "high": "alerting"} {
		require.NoError(t, q.UpsertAlarm(ctx, alarmsdb.UpsertAlarmParams{SiteID: "a", IdentityID: 1, AlarmType: alarm, State: state, TransitionID: alarm, Since: 1, ActiveSince: 1}))
	}
	found, err := db.IdentityAlarms(ctx, q, "a", 1, true, 2)
	require.NoError(t, err)
	require.Equal(t, []*db.IdentityAlarm{{IdentityID: 1, Type: alarms.High, State: alarms.Alerting}}, found)
}

// The registrations that failed do not take the place of those that were sent in what a transition keeps of its
// push: their errors are cut shorter until every registration fits
func TestRecordPushKeepsEveryRegistration(t *testing.T) {
	_, controlDB, _ := testutils.NewControlDBWithSite(t)
	q := controlDB.Alarms.Queries
	writeTransitions(t, q, transition{id: "a", site: "site1", at: time.Now()})
	push := db.AlarmPush{TransitionID: "a", PushNotification: db.PushNotification{Notification: "started", CollapseID: strings.Repeat("c", 32)}}
	for i := range int64(9) {
		push.Sends = append(push.Sends, db.PushSend{RegistrationID: i, App: "t1dcarer", Error: strings.Repeat("e", 256), Attempts: 3})
	}
	push.Sends = append(push.Sends, db.PushSend{RegistrationID: 9, App: "t1dcarer"})
	require.NoError(t, db.RecordPush(t.Context(), q, "site1", push, time.Now().UnixMilli()))
	rows, err := db.AlarmTransitions(t.Context(), q, "site1", 0, time.Now().UnixMilli()+1, nil, 100)
	require.NoError(t, err)
	var kept db.PushNotification
	require.NoError(t, json.Unmarshal([]byte(*rows[0].PushNotificationJson), &kept))
	require.Len(t, kept.Sends, 10)
	require.Equal(t, db.PushSend{RegistrationID: 9, App: "t1dcarer"}, kept.Sends[9], "the registration that was sent is kept")
	require.Equal(t, db.PushSend{RegistrationID: 0, App: "t1dcarer", Error: strings.Repeat("e", 128), Attempts: 3}, kept.Sends[0])
	require.Len(t, push.Sends[0].Error, 256, "the caller's sends are not changed")
}

// A site's snoozes are refused once it has its most snooze transitions of a day, as the alarms DB is every site's and
// in no site's size limit: a client that acks without end, as a GET of /api/v1/notifications/ack is, writes no more.
// A refused snooze writes nothing, another site's are not counted, and the site snoozes again a day later. The site's
// snoozes here are of 5 identities, each under its own share, and the one refused has none of its own.
func TestSnoozeAlarmsAreCappedForASiteADay(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, siteID, now := t.Context(), site.SiteDB.Subdomain, time.Now().UnixMilli()
	count := func(of string) int64 {
		n, err := controlDB.Alarms.Queries.CountSnoozeTransitionsSince(ctx, alarmsdb.CountSnoozeTransitionsSinceParams{SiteID: of, Since: 0})
		require.NoError(t, err)
		return n
	}
	snooze := func(of string, at int64) error {
		return controlDB.WriteAlarms(ctx, func(q *alarmsdb.Queries) error {
			_, err := db.SnoozeAlarms(ctx, q, of, 7, []alarms.Type{alarms.UrgentLow, alarms.Low}, at, at+1, alarms.ByNightscout)
			return err
		})
	}
	require.NoError(t, controlDB.WriteAlarms(ctx, func(q *alarmsdb.Queries) error {
		for i := range int64(db.MaxSnoozeTransitionsADay / 2) {
			if _, err := db.SnoozeAlarms(ctx, q, siteID, 100+i%5, []alarms.Type{alarms.UrgentLow, alarms.Low}, now+i, now+i+1, alarms.ByNightscout); err != nil {
				return err
			}
		}
		return nil
	}))
	require.EqualValues(t, db.MaxSnoozeTransitionsADay, count(siteID))

	require.ErrorIs(t, snooze(siteID, now+time.Hour.Milliseconds()), db.ErrTooManySnoozes)
	require.EqualValues(t, db.MaxSnoozeTransitionsADay, count(siteID), "nothing was written")
	require.NoError(t, snooze("other", now+time.Hour.Milliseconds()))
	require.NoError(t, snooze(siteID, now+25*time.Hour.Milliseconds()))
	require.EqualValues(t, db.MaxSnoozeTransitionsADay+2, count(siteID))
}

// One identity has at most a quarter of the site's snooze transitions of a day, so an identity that snoozes without
// end, as a follower's token can with the Snooze button's request, does not stop the site's other identities snoozing
// their alarms. A refused snooze writes nothing, and the identity snoozes again a day later.
func TestSnoozeAlarmsAreCappedForAnIdentityADay(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, siteID, now := t.Context(), site.SiteDB.Subdomain, time.Now().UnixMilli()
	count := func(identityID int64) int64 {
		n, err := controlDB.Alarms.Queries.CountSnoozeTransitionsSince(ctx, alarmsdb.CountSnoozeTransitionsSinceParams{SiteID: siteID, IdentityID: &identityID})
		require.NoError(t, err)
		return n
	}
	snooze := func(identityID int64, at int64) error {
		return controlDB.WriteAlarms(ctx, func(q *alarmsdb.Queries) error {
			_, err := db.SnoozeAlarms(ctx, q, siteID, identityID, []alarms.Type{alarms.High}, at, at+1, alarms.BySite)
			return err
		})
	}
	const follower, person = 8, 7
	require.NoError(t, controlDB.WriteAlarms(ctx, func(q *alarmsdb.Queries) error {
		for i := range int64(db.MaxSnoozeTransitionsADay) {
			if _, err := db.SnoozeAlarms(ctx, q, siteID, follower, []alarms.Type{alarms.High}, now+i, now+i+1, alarms.BySite); errors.Is(err, db.ErrTooManySnoozes) {
				break
			} else if err != nil {
				return err
			}
		}
		return nil
	}))
	require.EqualValues(t, db.MaxIdentitySnoozeTransitionsADay, count(follower), "the follower's snoozes stop at its share")
	require.ErrorIs(t, snooze(follower, now+time.Hour.Milliseconds()), db.ErrTooManySnoozes)
	require.EqualValues(t, db.MaxIdentitySnoozeTransitionsADay, count(follower), "nothing was written")

	require.NoError(t, snooze(person, now+time.Hour.Milliseconds()), "another identity of the site still snoozes")
	require.EqualValues(t, 1, count(person))
	require.NoError(t, snooze(follower, now+25*time.Hour.Milliseconds()))
}
