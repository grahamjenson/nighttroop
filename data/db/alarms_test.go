package db_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/alarms/alarming"
	"nighttroop.t1d.nz/utils/testutils"
)

// alerting is a check with the low on and true
var alerting = alarming.Check{On: []alarms.Type{alarms.Low}, Active: []alarms.Type{alarms.Low}}

// transitionIDs are the alarms and states of a site's alarm and snooze transitions, the newest first
func transitionIDs(t *testing.T, controlDB *db.ControlDB, site string) []string {
	alarmRows, err := controlDB.AlarmTransitions(t.Context(), site, 0, time.Now().UnixMilli()+time.Hour.Milliseconds(), nil, 100)
	require.NoError(t, err)
	snoozeRows, err := controlDB.SnoozeTransitions(t.Context(), site, 0, time.Now().UnixMilli()+time.Hour.Milliseconds(), nil, 100)
	require.NoError(t, err)
	var ids []string
	for _, row := range alarmRows {
		ids = append(ids, "alarm "+row.AlarmType+" "+row.State)
	}
	for _, row := range snoozeRows {
		ids = append(ids, "snooze "+row.AlarmType+" "+row.State)
	}
	return ids
}

// A check gives an identity an alarming workflow only when an alarm on is true, and gives the open one a check only
// when it is not its last. Each step keeps its transitions, and a transition ends at the next of its machine.
func TestCheckAlarming(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx, now := t.Context(), time.Now().UnixMilli()
	id, err := controlDB.CheckAlarming(ctx, "a", 1, nil, alarming.Check{On: []alarms.Type{alarms.Low}}, now)
	require.NoError(t, err)
	require.Empty(t, id, "no alarm is true, so no workflow")

	id, err = controlDB.CheckAlarming(ctx, "a", 1, nil, alerting, now)
	require.NoError(t, err)
	require.NotEmpty(t, id)
	open, err := controlDB.OpenAlarmings(ctx, "a")
	require.NoError(t, err)
	require.Equal(t, alarms.Alerting, open[1].Alarming.Machines.Alarms[alarms.Low].State)
	same, err := controlDB.CheckAlarming(ctx, "a", 1, open[1], alerting, now+60000)
	require.NoError(t, err)
	require.Empty(t, same, "the check is the last one, so the workflow is not given it")

	_, err = controlDB.CheckAlarming(ctx, "a", 1, open[1], alarming.Check{On: []alarms.Type{alarms.Low}}, now+120000)
	require.NoError(t, err)
	open, err = controlDB.OpenAlarmings(ctx, "a")
	require.NoError(t, err)
	require.Empty(t, open, "no alarm is active or snoozed, so the workflow ended")
	rows, err := controlDB.AlarmTransitions(ctx, "a", 0, now+time.Hour.Milliseconds(), nil, 100)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, []string{"inactive", "alerting"}, []string{rows[0].State, rows[1].State})
	require.Equal(t, now+120000, *rows[1].EndedAt)
	require.Nil(t, rows[0].EndedAt)
	var details db.AlarmDetails
	require.NoError(t, json.Unmarshal([]byte(*rows[1].DetailsJson), &details))
	require.NotEmpty(t, details.Rule)
	var pushed db.PushNotification
	require.NoError(t, json.Unmarshal([]byte(*rows[1].PushNotificationJson), &pushed))
	require.Equal(t, "started", pushed.Notification)
}

// Each site's workflows are its own: a read gives none of another site's, and a site that is deleted has its own
// deleted
func TestAlarmsAreOfOneSite(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, siteID, now := t.Context(), site.SiteDB.Subdomain, time.Now().UnixMilli()
	for _, of := range []string{siteID, "other"} {
		_, err := controlDB.CheckAlarming(ctx, of, 1, nil, alerting, now)
		require.NoError(t, err)
	}
	require.Equal(t, []string{"alarm low alerting"}, transitionIDs(t, controlDB, siteID))
	open, err := controlDB.OpenAlarmings(ctx, siteID)
	require.NoError(t, err)
	require.Len(t, open, 1)

	_, err = controlDB.DeleteSites(ctx, []string{siteID})
	require.NoError(t, err)
	require.Empty(t, transitionIDs(t, controlDB, siteID))
	open, err = controlDB.OpenAlarmings(ctx, siteID)
	require.NoError(t, err)
	require.Empty(t, open)
	require.Equal(t, []string{"alarm low alerting"}, transitionIDs(t, controlDB, "other"))
	sites, err := controlDB.AlarmingSites(ctx)
	require.NoError(t, err)
	require.Equal(t, []string{"other"}, sites)
}

// A snooze of some of an identity's alarms moves each snooze machine to snoozed, from now to its until, for at most a
// day. A new snooze takes the place of one not ended, which then ends: no other identity's and no other alarm's. An
// alarm the code does not know, and a reason that is not a person's, are refused, and give nothing.
func TestSnoozeAlarms(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, siteID := t.Context(), site.SiteDB.Subdomain
	now := time.Now().UnixMilli()
	snooze := func(identity int64, types []alarms.Type, at, until int64, reason alarms.Reason) error {
		return controlDB.SnoozeAlarms(ctx, siteID, identity, types, at, until, reason, false)
	}
	transitions := func(identity int64) []string {
		rows, err := controlDB.SnoozeTransitions(ctx, siteID, 0, now+time.Hour.Milliseconds(), &identity, 100)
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

	require.NoError(t, snooze(7, []alarms.Type{alarms.UrgentLow, alarms.Low}, now, now+1800000, alarms.BySite))
	require.NoError(t, snooze(9, []alarms.Type{alarms.Low}, now, now+1800000, alarms.ByNightscout))
	require.NoError(t, snooze(7, []alarms.Type{alarms.Low}, now+60000, now+48*3600000, alarms.ByNightscout))
	// Two transitions of the same time are in no set order
	require.ElementsMatch(t, []string{"low snoozed nightscout at 60 until 86460 open", "urgent_low snoozed site at 0 until 1800 open",
		"low snoozed site at 0 until 1800 ended 60"}, transitions(7))
	require.Equal(t, []string{"low snoozed nightscout at 0 until 1800 open"}, transitions(9))
	found, err := controlDB.IdentityAlarms(ctx, siteID, 7, true, now+120000)
	require.NoError(t, err)
	require.Equal(t, []*db.IdentityAlarm{{IdentityID: 7, Type: alarms.UrgentLow, State: alarms.Inactive, SnoozedUntil: new(now + 1800000)},
		{IdentityID: 7, Type: alarms.Low, State: alarms.Inactive, SnoozedUntil: new(now + 86460000)}}, found)

	require.ErrorContains(t, snooze(7, []alarms.Type{alarms.Low, "ketones"}, now+120000, now+1800000, alarms.BySite), `"ketones"`)
	require.Error(t, snooze(7, []alarms.Type{alarms.Low}, now+120000, now+1800000, alarms.Expired))
	require.Len(t, transitions(7), 3, "nothing was given")
}

// An alarm in a state the code does not know is not in the identity's alarms
func TestAnAlarmInAStateTheCodeDoesNotKnowIsInactive(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx := t.Context()
	m, err := alarming.Machine()
	require.NoError(t, err)
	_, err = db.StartWorkflow(ctx, controlDB.Workflows, m, db.WorkflowOf{SiteID: "a", IdentityID: 1}, alarming.Alarming{Machines: alarms.Machines{
		Alarms: map[alarms.Type]alarms.AlarmMachine{alarms.Low: {State: "muted"}, alarms.High: {State: alarms.Alerting}}}}, 1)
	require.NoError(t, err)
	found, err := controlDB.IdentityAlarms(ctx, "a", 1, true, 2)
	require.NoError(t, err)
	require.Equal(t, []*db.IdentityAlarm{{IdentityID: 1, Type: alarms.High, State: alarms.Alerting}}, found)
}

// The registrations that failed do not take the place of those that were sent in what a push effect keeps: their
// errors are cut shorter until every registration fits
func TestRecordPushKeepsEveryRegistration(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, siteID, now := t.Context(), site.SiteDB.Subdomain, time.Now().UnixMilli()
	workflowID, err := controlDB.CheckAlarming(ctx, siteID, 1, nil, alerting, now)
	require.NoError(t, err)
	effects, err := controlDB.Workflows.Queries.SiteWorkflowEffectsOfRange(ctx, workflowdb.SiteWorkflowEffectsOfRangeParams{SiteID: siteID, Kind: db.AlarmingKind,
		From: 0, To: now + 1, Name: "push", Limit: 10})
	require.NoError(t, err)
	require.Len(t, effects, 1)
	push := db.AlarmPush{WorkflowID: workflowID, EffectKey: effects[0].EffectKey, PushNotification: db.PushNotification{Notification: "started", CollapseID: strings.Repeat("c", 32)}}
	for i := range int64(9) {
		push.Sends = append(push.Sends, db.PushSend{RegistrationID: i, App: "t1dcarer", Error: strings.Repeat("e", 256), Attempts: 3})
	}
	push.Sends = append(push.Sends, db.PushSend{RegistrationID: 9, App: "t1dcarer"})
	require.NoError(t, controlDB.RecordPush(ctx, push))
	rows, err := controlDB.AlarmTransitions(ctx, siteID, 0, now+1, nil, 100)
	require.NoError(t, err)
	var kept db.PushNotification
	require.NoError(t, json.Unmarshal([]byte(*rows[0].PushNotificationJson), &kept))
	require.NotNil(t, rows[0].PushNotificationAt, "it was sent to a registration")
	require.Len(t, kept.Sends, 10)
	require.Equal(t, db.PushSend{RegistrationID: 9, App: "t1dcarer"}, kept.Sends[9], "the registration that was sent is kept")
	require.Equal(t, db.PushSend{RegistrationID: 0, App: "t1dcarer", Error: strings.Repeat("e", 128), Attempts: 3}, kept.Sends[0])
	require.Len(t, push.Sends[0].Error, 256, "the caller's sends are not changed")
}

// A push that ends before the runner keeps that its effect was sent, as one to a push service that answers at once
// does, still keeps what it sent: the runner's write of what the sender returned does not take its place
func TestAPushThatEndsBeforeItsSendIsKeptKeepsWhatItSent(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, siteID, now := t.Context(), site.SiteDB.Subdomain, time.Now().UnixMilli()
	recorded := make(chan error, 1)
	controlDB.AlarmEffects.Push = func(ctx context.Context, e db.WorkflowEffect) (any, error) {
		push, err := db.AlarmPushOf(e)
		if err != nil {
			return nil, err
		}
		sent := push
		sent.Sends = []db.PushSend{{RegistrationID: 9, App: "t1dcarer"}}
		go func() { recorded <- controlDB.RecordPush(context.WithoutCancel(ctx), sent) }()
		// The push has the time to end before the sender returns
		time.Sleep(100 * time.Millisecond)
		return push.PushNotification, nil
	}
	_, err := controlDB.CheckAlarming(ctx, siteID, 1, nil, alerting, now)
	require.NoError(t, err)
	require.NoError(t, <-recorded)
	rows, err := controlDB.AlarmTransitions(ctx, siteID, 0, now+1, nil, 100)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	var kept db.PushNotification
	require.NoError(t, json.Unmarshal([]byte(*rows[0].PushNotificationJson), &kept))
	require.Equal(t, []db.PushSend{{RegistrationID: 9, App: "t1dcarer"}}, kept.Sends, "what the push sent is kept")
	require.NotNil(t, rows[0].PushNotificationAt, "with when the runner sent it")
}

// A site's snoozes are refused once it has its most snoozes of a day, as the workflow DB is every site's and in no
// site's size limit: a client that acks without end, as a GET of /api/v1/notifications/ack is, gives no more. A
// refused snooze gives nothing, another site's are not counted, and the site snoozes again a day later. The site's
// snoozes here are of 5 identities, each under its own share, and the one refused has none of its own.
func TestSnoozeAlarmsAreCappedForASiteADay(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, siteID, now := t.Context(), site.SiteDB.Subdomain, time.Now().UnixMilli()
	count := func(of string) int64 {
		n, err := controlDB.CountSnoozes(ctx, of, nil, 0)
		require.NoError(t, err)
		return n
	}
	snooze := func(of string, at int64) error {
		return controlDB.SnoozeAlarms(ctx, of, 7, []alarms.Type{alarms.UrgentLow, alarms.Low}, at, at+1, alarms.ByNightscout, false)
	}
	testutils.FillSnoozes(t, controlDB, siteID, db.MaxSnoozeTransitionsADay, now, alarms.ByNightscout)
	require.EqualValues(t, db.MaxSnoozeTransitionsADay, count(siteID))

	require.ErrorIs(t, snooze(siteID, now+time.Hour.Milliseconds()), db.ErrTooManySnoozes)
	require.EqualValues(t, db.MaxSnoozeTransitionsADay, count(siteID), "nothing was given")
	require.NoError(t, snooze("other", now+time.Hour.Milliseconds()))
	require.NoError(t, snooze(siteID, now+25*time.Hour.Milliseconds()))
	require.EqualValues(t, db.MaxSnoozeTransitionsADay+2, count(siteID))
}

// One identity has at most a quarter of the site's snoozes of a day, so an identity that snoozes without end, as a
// follower's token can with the Snooze button's request, does not stop the site's other identities snoozing their
// alarms. A refused snooze gives nothing, and the identity snoozes again a day later.
func TestSnoozeAlarmsAreCappedForAnIdentityADay(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, siteID, now := t.Context(), site.SiteDB.Subdomain, time.Now().UnixMilli()
	count := func(identityID int64) int64 {
		n, err := controlDB.CountSnoozes(ctx, siteID, &identityID, 0)
		require.NoError(t, err)
		return n
	}
	snooze := func(identityID int64, at int64) error {
		return controlDB.SnoozeAlarms(ctx, siteID, identityID, []alarms.Type{alarms.High}, at, at+1, alarms.BySite, false)
	}
	const follower, person = 8, 7
	// 5 alarms a snooze, as the cap counts the alarms snoozed and each snooze reads every one before it
	for i := range int64(db.MaxIdentitySnoozeTransitionsADay / 5) {
		require.NoError(t, controlDB.SnoozeAlarms(ctx, siteID, follower, alarms.Types[:5], now+i, now+i+1, alarms.BySite, false))
	}
	require.EqualValues(t, db.MaxIdentitySnoozeTransitionsADay, count(follower))
	require.ErrorIs(t, snooze(follower, now+time.Hour.Milliseconds()), db.ErrTooManySnoozes, "the follower's snoozes stop at its share")
	require.EqualValues(t, db.MaxIdentitySnoozeTransitionsADay, count(follower), "nothing was given")

	require.NoError(t, snooze(person, now+time.Hour.Milliseconds()), "another identity of the site still snoozes")
	require.EqualValues(t, 1, count(person))
	require.NoError(t, snooze(follower, now+25*time.Hour.Milliseconds()))
}
