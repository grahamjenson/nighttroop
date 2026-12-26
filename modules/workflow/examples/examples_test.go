package examples_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grahamjenson/nighttroop/modules/workflow"
	"github.com/grahamjenson/nighttroop/modules/workflow/examples"
)

const minute = int64(60_000)

// event is an input of an event and its payload, at minutes from the start
func event(minutes int64, name, payload string) workflow.Input {
	in := workflow.Input{At: minutes * minute, Event: name}
	if payload != "" {
		in.Payload = json.RawMessage(payload)
	}
	return in
}

// tick is an input of only the time, at minutes from the start
func tick(minutes int64) workflow.Input { return workflow.Input{At: minutes * minute} }

// story starts a workflow, steps it by each input, and is the state after each, the lines explaining every step, and
// the effects sent. It replays the steps, as JSON keeps them, to the same records, so each step is the same each time.
func story[C any](t *testing.T, m *workflow.Machine[C], c C, inputs ...workflow.Input) ([]string, []string, []string) {
	t.Helper()
	start, rec, err := m.Start(c, 0)
	require.NoError(t, err)
	s, lines, effects := start, m.Definition.Explain(rec), names(rec)
	var states []string
	var records []workflow.Record
	for _, in := range inputs {
		s, rec, err = m.Step(s, in)
		require.NoError(t, err)
		states, lines, effects = append(states, s.State), append(lines, m.Definition.Explain(rec)...), append(effects, names(rec)...)
		records = append(records, rec)
	}
	stored, err := json.Marshal(records)
	require.NoError(t, err)
	var kept []workflow.Record
	require.NoError(t, json.Unmarshal(stored, &kept))
	replayed, err := m.Replay(start, kept)
	require.NoError(t, err)
	assert.Equal(t, s, replayed)
	return states, lines, effects
}

func names(rec workflow.Record) []string {
	var names []string
	for _, effect := range rec.Effects {
		names = append(names, effect.Name)
	}
	return names
}

// A low pushes each 5 minutes, and pushes the followers after 3 pushes with no answer, until an ack snoozes it. When
// the snooze ends it watches again, and a reading in range clears it.
func TestAlarm(t *testing.T) {
	m, err := examples.AlarmMachine()
	require.NoError(t, err)
	states, lines, effects := story(t, m, examples.Alarm{Below: 70},
		event(1, "reading", `{"glucose": 90}`),
		event(5, "reading", `{"glucose": 65}`),
		tick(10), tick(15), tick(20),
		event(21, "reading", `{"glucose": 60}`),
		event(22, "ack", ""),
		event(30, "reading", `{"glucose": 62}`),
		tick(52),
		event(55, "reading", `{"glucose": 66}`),
		event(57, "reading", `{"glucose": 80}`),
	)
	assert.Equal(t, []string{"watching", "alarming", "alarming", "alarming", "escalated", "escalated", "snoozed", "snoozed",
		"watching", "alarming", "watching"}, states)
	assert.Equal(t, []string{"push", "push", "push", "push", "push_followers", "push", "push"}, effects)
	assert.Equal(t, []string{
		"1970-01-01 00:00:00: the start moved to watching, as the workflow started",
		"1970-01-01 00:01:00: watching moved to check, as the event reading",
		"1970-01-01 00:01:00: check moved to watching, as the answer to \"Is the reading under the alarm's level?\" is no: 90 mg/dL is not under 70",
		"1970-01-01 00:05:00: watching moved to check, as the event reading",
		"1970-01-01 00:05:00: check moved to alert, as the answer to \"Is the reading under the alarm's level?\" is yes: 65 mg/dL is under 70",
		"1970-01-01 00:05:00: alert moved to alarming, as the answer to \"Did 3 pushes have no answer?\" is no: push 1",
		"1970-01-01 00:05:00: sent push (3.0)",
		"1970-01-01 00:10:00: alarming moved to alert, as its wait ended",
		"1970-01-01 00:10:00: alert moved to alarming, as the answer to \"Did 3 pushes have no answer?\" is no: push 2",
		"1970-01-01 00:10:00: sent push (4.0)",
		"1970-01-01 00:15:00: alarming moved to alert, as its wait ended",
		"1970-01-01 00:15:00: alert moved to alarming, as the answer to \"Did 3 pushes have no answer?\" is no: push 3",
		"1970-01-01 00:15:00: sent push (5.0)",
		"1970-01-01 00:20:00: alarming moved to alert, as its wait ended",
		"1970-01-01 00:20:00: alert moved to escalated, as the answer to \"Did 3 pushes have no answer?\" is yes: push 4, and 3 had no answer",
		"1970-01-01 00:20:00: sent push (6.0)",
		"1970-01-01 00:20:00: sent push_followers (6.1)",
		"1970-01-01 00:21:00: escalated moved to recheck, as the event reading",
		"1970-01-01 00:21:00: recheck moved to no_answer, as the answer to \"Is the reading still under the alarm's level?\" is yes: 60 mg/dL is still under 70",
		"1970-01-01 00:21:00: no_answer moved to escalated, as the answer to \"Did 3 pushes have no answer?\" is yes: 4 pushes had no answer",
		"1970-01-01 00:22:00: escalated moved to snooze, as the event ack",
		"1970-01-01 00:22:00: snooze moved to snoozed, as it is done: the ack snoozes it for 30m0s",
		"1970-01-01 00:30:00: The event reading did not move snoozed",
		"1970-01-01 00:52:00: snoozed moved to watching, as its wait ended",
		"1970-01-01 00:55:00: watching moved to check, as the event reading",
		"1970-01-01 00:55:00: check moved to alert, as the answer to \"Is the reading under the alarm's level?\" is yes: 66 mg/dL is under 70",
		"1970-01-01 00:55:00: alert moved to alarming, as the answer to \"Did 3 pushes have no answer?\" is no: push 1",
		"1970-01-01 00:55:00: sent push (10.0)",
		"1970-01-01 00:57:00: alarming moved to recheck, as the event reading",
		"1970-01-01 00:57:00: recheck moved to watching, as the answer to \"Is the reading still under the alarm's level?\" is no: 80 mg/dL is not under 70",
		"1970-01-01 00:57:00: sent push (11.0)",
	}, lines)
}

// Each low is a period of the context, which a page of alarms shows, and a push expires when the next is sent
func TestAlarmPeriods(t *testing.T) {
	m, err := examples.AlarmMachine()
	require.NoError(t, err)
	s, _, err := m.Start(examples.Alarm{Below: 70}, 0)
	require.NoError(t, err)

	s, rec, err := m.Step(s, event(5, "reading", `{"glucose": 65}`))
	require.NoError(t, err)
	assert.Equal(t, []examples.Period{{StartedAt: 5 * minute, Reason: "65 mg/dL is under 70"}}, s.Context.Periods)
	assert.Equal(t, 12*minute, *rec.Effects[0].ExpiresAt)

	s, rec, err = m.Step(s, event(7, "reading", `{"glucose": 80}`))
	require.NoError(t, err)
	assert.Equal(t, []examples.Period{{StartedAt: 5 * minute, EndedAt: new(7 * minute), Reason: "65 mg/dL is under 70"}}, s.Context.Periods)
	assert.Equal(t, 67*minute, *rec.Effects[0].ExpiresAt, "the push that the alarm cleared")

	for i := range int64(12) {
		s, _, err = m.Step(s, event(10+2*i, "reading", `{"glucose": 60}`))
		require.NoError(t, err)
		s, _, err = m.Step(s, event(11+2*i, "reading", `{"glucose": 90}`))
		require.NoError(t, err)
	}
	require.Len(t, s.Context.Periods, 10, "only the newest periods are kept")
	assert.Equal(t, 14*minute, s.Context.Periods[0].StartedAt)
	assert.Equal(t, 33*minute, *s.Context.Periods[9].EndedAt)
}

// A snooze is 1 to 1440 minutes, so a step with another fails, and the alarm is as it was
func TestAlarmRefusesALongSnooze(t *testing.T) {
	m, err := examples.AlarmMachine()
	require.NoError(t, err)
	s, _, err := m.Start(examples.Alarm{Below: 70}, 0)
	require.NoError(t, err)
	s, _, err = m.Step(s, event(1, "reading", `{"glucose": 50}`))
	require.NoError(t, err)
	same, _, err := m.Step(s, event(2, "snooze", `{"minutes": 100000}`))
	assert.ErrorContains(t, err, "1 to 1440 minutes")
	assert.Equal(t, s, same)
}

// A connector that never synced is disabled by a failed sync, until its credentials are saved again. One that synced
// waits twice as long after each failed sync, and a minute again after a sync that works.
func TestConnector(t *testing.T) {
	m, err := examples.ConnectorMachine()
	require.NoError(t, err)
	states, lines, _ := story(t, m, examples.Connector{},
		event(0, "sync_failed", `{"error": "401 Unauthorized"}`),
		event(9, "saved", ""),
		event(10, "synced", `{"records": 288}`),
		tick(11),
		tick(14),
		tick(16),
		event(16, "synced", `{"records": 5}`),
	)
	assert.Equal(t, []string{"disabled", "fetching", "waiting", "fetching", "backing_off", "fetching", "waiting"}, states)
	assert.Equal(t, []string{
		"1970-01-01 00:00:00: the start moved to request, as the workflow started",
		"1970-01-01 00:00:00: request moved to fetching, as it is done",
		"1970-01-01 00:00:00: sent fetch (1.0)",
		"1970-01-01 00:00:00: fetching moved to failed, as the event sync_failed",
		"1970-01-01 00:00:00: failed moved to disabled, as the answer to \"Did it ever sync?\" is no: 401 Unauthorized, and it never synced",
		"1970-01-01 00:09:00: disabled moved to reset, as the event saved",
		"1970-01-01 00:09:00: reset moved to request, as it is done: the credentials were saved",
		"1970-01-01 00:09:00: request moved to fetching, as it is done",
		"1970-01-01 00:09:00: sent fetch (3.0)",
		"1970-01-01 00:10:00: fetching moved to succeeded, as the event synced",
		"1970-01-01 00:10:00: succeeded moved to waiting, as it is done: it added 288 records",
		"1970-01-01 00:11:00: waiting moved to request, as its wait ended",
		"1970-01-01 00:11:00: request moved to fetching, as it is done",
		"1970-01-01 00:11:00: sent fetch (5.0)",
		"1970-01-01 00:14:00: fetching moved to failed, as its wait ended",
		"1970-01-01 00:14:00: failed moved to backing_off, as the answer to \"Did it ever sync?\" is yes: no answer in 2 minutes, 1 in a row, so it waits 2m0s",
		"1970-01-01 00:16:00: backing_off moved to request, as its wait ended",
		"1970-01-01 00:16:00: request moved to fetching, as it is done",
		"1970-01-01 00:16:00: sent fetch (7.0)",
		"1970-01-01 00:16:00: fetching moved to succeeded, as the event synced",
		"1970-01-01 00:16:00: succeeded moved to waiting, as it is done: it added 5 records",
	}, lines)
}

// A link that is not opened in a day expires, and a new one can be asked for, but no more than 3 are sent. A link
// opened verifies the email, and the workflow ends.
func TestEmail(t *testing.T) {
	m, err := examples.EmailMachine()
	require.NoError(t, err)
	day := int64(24 * 60)

	states, _, effects := story(t, m, examples.Email{}, tick(day), event(day+1, "resend", ""), event(day+2, "verified", ""), event(day+3, "resend", ""))
	assert.Equal(t, []string{"expired", "waiting", "verified", "verified"}, states)
	assert.Equal(t, []string{"email", "email"}, effects)

	states, lines, effects := story(t, m, examples.Email{}, event(1, "resend", ""), event(2, "resend", ""), event(3, "resend", ""), event(4, "verified", ""))
	assert.Equal(t, []string{"waiting", "waiting", "given_up", "given_up"}, states)
	assert.Equal(t, []string{"email", "email", "email"}, effects)
	assert.Contains(t, lines, "1970-01-01 00:03:00: send moved to given_up, as the answer to \"Were fewer than 3 links sent?\" is no: 3 links were sent")
}
