package alarming_test

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grahamjenson/nighttroop/modules/sugarql"
	"github.com/grahamjenson/nighttroop/modules/workflow"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/alarms/alarming"
	"nighttroop.t1d.nz/utils/settings"
)

const minute = int64(60_000)

// run is an identity's alarms as alarming workflows: none open, or one, with the records of its steps to replay as it
// ends
type run struct {
	t       *testing.T
	m       *workflow.Machine[alarming.Alarming]
	start   workflow.Snapshot[alarming.Alarming]
	s       *workflow.Snapshot[alarming.Alarming]
	records []workflow.Record
	lines   []string
	// seen is each state with each way a step left it
	seen map[string]bool
}

func newRun(t *testing.T) *run {
	m, err := alarming.Machine()
	require.NoError(t, err)
	return &run{t: t, m: m, seen: map[string]bool{}}
}

// event gives the open alarming workflow an event in one step, as db.StepWorkflow does, whatever time has passed. It
// opens one if there is none and the event opens it, and is the pushes sent.
func (r *run) event(name string, payload any, at int64) []alarming.Push {
	r.t.Helper()
	if c, ok := payload.(alarming.Check); r.s == nil && ok && !alarming.Opens(c) {
		return nil
	}
	if r.s == nil {
		start, rec, err := r.m.Start(alarming.Alarming{}, at)
		require.NoError(r.t, err)
		for _, move := range rec.Moves {
			r.seen[move.From+" "+move.By] = true
		}
		r.start, r.s, r.records, r.lines = start, &start, nil, append(r.lines, r.m.Definition.Explain(rec)...)
	}
	packed, err := json.Marshal(payload)
	require.NoError(r.t, err)
	return r.step(workflow.Input{At: at, Event: name, Payload: packed})
}

// step steps the open alarming workflow, and is the pushes sent. One that ends is replayed from its records.
func (r *run) step(in workflow.Input) []alarming.Push {
	next, rec, err := r.m.Step(*r.s, in)
	require.NoError(r.t, err)
	for _, move := range rec.Moves {
		r.seen[move.From+" "+move.By] = true
	}
	context, err := json.Marshal(next.Context)
	require.NoError(r.t, err)
	require.LessOrEqual(r.t, len(context), 16384, "the context fits its column")
	r.s, r.records, r.lines = &next, append(r.records, rec), append(r.lines, r.m.Definition.Explain(rec)...)
	var pushes []alarming.Push
	for _, effect := range rec.Effects {
		if effect.Name != "push" {
			continue
		}
		var push alarming.Push
		require.NoError(r.t, json.Unmarshal(effect.Payload, &push))
		pushes = append(pushes, push)
	}
	if r.s.State == "renewed" {
		// The runner starts a new workflow with its context, which goes on from its alarms, and gives it the event if
		// the one that ended did not read it
		start, started, err := r.m.Start(r.s.Context, in.At)
		require.NoError(r.t, err)
		for _, move := range started.Moves {
			r.seen[move.From+" "+move.By] = true
		}
		r.start, r.s, r.records, r.lines = start, &start, nil, append(r.lines, r.m.Definition.Explain(started)...)
		if !r.m.Definition.Read(rec) {
			return append(pushes, r.step(in)...)
		}
	}
	if r.s.State == "over" {
		replayed, err := r.m.Replay(r.start, r.records)
		require.NoError(r.t, err)
		require.Equal(r.t, *r.s, replayed)
		r.s = nil
	}
	return pushes
}

// state is the alarming workflow's state, or over when none is open
func (r *run) state() string {
	if r.s == nil {
		return "over"
	}
	return r.s.State
}

// machines are the alarming workflow's machines, or none when no alarming workflow is open
func (r *run) machines() alarms.Machines {
	if r.s == nil {
		return alarms.Machines{}
	}
	return r.s.Context.Machines
}

// stepOld is a check of the machines by alarms.Step alone, which never end, and is their pushes
func stepOld(t *testing.T, m *alarms.Machines, c alarming.Check, now int64) []alarming.Push {
	in := alarms.Input{Active: map[alarms.Type]bool{}, Now: now, WakeUrgent: c.WakeUrgent, Silent: c.Silent, Held: c.Held}
	for _, alarm := range alarms.Every(settings.SettingsValues{}) {
		if slices.Contains(c.On, alarm.Type()) {
			in.Alarms = append(in.Alarms, alarm)
		}
	}
	for _, t := range c.Active {
		in.Active[t] = true
	}
	before := *m
	r, err := alarms.Step(*m, in)
	require.NoError(t, err)
	*m = r.Machines
	var pushes []alarming.Push
	for _, n := range r.Notifications {
		since := r.Machines.Alarms[n.Type].ActiveSince
		if n.Kind == alarms.Cleared {
			since = before.Alarms[n.Type].ActiveSince
		}
		pushes = append(pushes, alarming.Push{Type: n.Type, Kind: n.Kind, At: n.At, ActiveSince: since})
	}
	return pushes
}

// snoozeOld is a snooze of the machines by alarms.Machines.Snooze alone
func snoozeOld(t *testing.T, m *alarms.Machines, s alarming.Snooze, now int64) {
	for _, alarm := range s.Types {
		if s.OnlyAlerting && m.Alarms[alarm].State != alarms.Alerting {
			continue
		}
		machine, _, err := m.Snooze(alarm, now, s.Until, s.Reason)
		require.NoError(t, err)
		if m.Snoozes == nil {
			m.Snoozes = map[alarms.Type]alarms.SnoozeMachine{}
		}
		m.Snoozes[alarm] = machine
	}
}

// states are each machine's state, a snooze with its end, with no state as inactive or awake
func states(m alarms.Machines) []string {
	var states []string
	for _, t := range alarms.Types {
		alarm, snooze := cmp.Or(m.Alarms[t].State, alarms.Inactive), cmp.Or(m.Snoozes[t].State, alarms.Awake)
		until := int64(0)
		if snooze == alarms.Asleep {
			until = m.Snoozes[t].Until
		}
		states = append(states, fmt.Sprintf("%s %s %s %d", t, alarm, snooze, until))
	}
	return states
}

// An alarming workflow pushes as alarms.Step alone does, though it ends when no alarm is active or snoozed and the next
// starts again from nothing: random checks and snoozes of each type give the same pushes and the same states both
// ways. Each event is one step at its time, with no step of the time alone before it, as db.StepWorkflow reads an
// event before it steps by the time. One time in 3 the event arrives exactly as a repeat is due or a snooze ends, or
// 1 ms before or after, and one in 7 at the time of the event before it. A check uses its own rules, and a snooze the
// rules of the last check. The workflow's state is alarming exactly when an alarm alerts, and each answer of each
// question is given.
func TestAlarmingPushesAsAlarmsStepDoes(t *testing.T) {
	seen := map[string]bool{}
	for seed := range uint64(200) {
		rnd := rand.New(rand.NewPCG(seed, 1))
		r, old, now, last := newRun(t), alarms.Machines{}, int64(0), alarming.Check{}
		r.seen = seen
		wake := rnd.IntN(2) == 0
		var on, active []alarms.Type
		for i := range 150 {
			now += int64(rnd.IntN(7)) * minute
			if rnd.IntN(50) == 0 {
				now += 24 * 60 * minute // a day, so the workflow renews
			}
			if due, ok := nextChange(old); ok && due-1 > now && rnd.IntN(3) == 0 {
				now = due + int64(rnd.IntN(3)-1)
			}
			if i%40 == 0 {
				on = random(rnd, alarms.Types, 2)
			}
			for _, t := range on {
				if rnd.IntN(4) == 0 {
					if slices.Contains(active, t) {
						active = slices.DeleteFunc(active, func(a alarms.Type) bool { return a == t })
					} else {
						active = append(active, t)
					}
				}
			}
			var pushes, oldPushes []alarming.Push
			switch rnd.IntN(10) {
			case 0:
				s := alarming.Snooze{Types: random(rnd, alarms.Types, 4), Until: now + int64(rnd.IntN(90)-5)*minute, Reason: alarms.BySite}
				if rnd.IntN(2) == 0 {
					s.Reason, s.OnlyAlerting = alarms.ByNightscout, true
				}
				snoozeOld(t, &old, s, now)
				oldPushes = stepOld(t, &old, last, now)
				pushes = r.event("snooze", s, now)
			default:
				last = alarming.Check{On: on, Active: slices.Clone(active), WakeUrgent: wake, Silent: rnd.IntN(20) == 0, Held: rnd.IntN(10) == 0}
				oldPushes = stepOld(t, &old, last, now)
				pushes = r.event("check", last, now)
			}
			require.Equal(t, oldPushes, pushes, "seed %d, input %d at %d", seed, i, now)
			require.Equal(t, states(old), states(r.machines()), "seed %d, input %d at %d", seed, i, now)
			alerting := slices.ContainsFunc(alarms.Types, func(t alarms.Type) bool { return old.Alarms[t].State == alarms.Alerting })
			require.Equal(t, alerting, r.state() == "alarming", "seed %d, input %d at %d: %s", seed, i, now, r.state())
		}
	}
	for id, state := range newRun(t).m.Definition.States {
		for outcome := range state.Next {
			if outcome == "renew" {
				continue // a workflow checked for a day renews, which TestRenewedADayOld steps
			}
			assert.True(t, seen[id+" "+outcome], "no step left %s by %s", id, outcome)
		}
		for event := range state.On {
			assert.True(t, seen[id+" "+event], "no step left %s by %s", id, event)
		}
	}
}

// An alarm that alerts for a day, or a snooze that is snoozed again for a day, renews the workflow at the check after
// it is a day old. The new workflow goes on from its alarms, so the pushes go on as before.
func TestRenewedADayOld(t *testing.T) {
	r := newRun(t)
	low := alarming.Check{On: []alarms.Type{alarms.UrgentLow}, Active: []alarms.Type{alarms.UrgentLow}, Vars: map[alarms.Type]sugarql.Vars{alarms.UrgentLow: {"urgent_low": 55.0}}}
	r.event("check", low, minute)
	day := 24 * 60 * minute
	for at := 6 * minute; at <= day; at += 5 * minute {
		require.Len(t, r.event("check", low, at), 1)
		require.Equal(t, "alarming", r.state())
	}
	assert.Equal(t, []alarming.Push{{Type: alarms.UrgentLow, Kind: alarms.Repeated, At: day + minute, ActiveSince: minute}}, r.event("check", low, day+minute))
	assert.Contains(t, r.lines, "1970-01-02 00:01:00: any_alerting moved to renewed, as the answer to \"Does an alarm alert?\" is renew: urgent_low alerts, and the workflow is a day old")
	assert.Equal(t, "alarming", r.state())
	assert.Equal(t, day+minute, r.s.Context.Since)
	assert.Equal(t, []alarming.Push{{Type: alarms.UrgentLow, Kind: alarms.Repeated, At: day + 6*minute, ActiveSince: minute}}, r.event("check", low, day+6*minute))

	r = newRun(t)
	snooze := alarming.Snooze{Types: []alarms.Type{alarms.UrgentLow}, Reason: alarms.BySite}
	for at := minute; at <= day+minute; at += 60 * minute {
		snooze.Until = at + 90*minute
		r.event("snooze", snooze, at)
	}
	assert.Contains(t, r.lines, "1970-01-02 00:01:00: any_snoozed moved to renewed, as the answer to \"Is an alarm snoozed?\" is renew: urgent_low is snoozed until 1970-01-02 01:31:00, and the workflow is a day old")
	assert.Equal(t, "snoozing", r.state())
}

// nextChange is when alarms.Step alone next changes with no change of a rule: the first repeat of an alerting alarm or
// end of a snooze, if there is one
func nextChange(m alarms.Machines) (int64, bool) {
	next := int64(math.MaxInt64)
	for _, t := range alarms.Types {
		if m.Snoozes[t].State == alarms.Asleep {
			next = min(next, m.Snoozes[t].Until)
		}
		if m.Alarms[t].State == alarms.Alerting {
			next = min(next, m.Alarms[t].NotifiedAt+t.RepeatMs())
		}
	}
	return next, next != math.MaxInt64
}

// An urgent low started, and the next reading, 5 minutes later, is in range. Its check arrives as the repeat is due.
// The check uses its own rules, so the phone gets cleared, and no repeated of an alarm that cleared before it.
func TestCheckAsTheRepeatIsDueUsesItsOwnRules(t *testing.T) {
	r := newRun(t)
	low := alarming.Check{On: []alarms.Type{alarms.UrgentLow}, Active: []alarms.Type{alarms.UrgentLow}}
	require.Len(t, r.event("check", low, minute), 1)
	assert.Equal(t, []alarming.Push{{Type: alarms.UrgentLow, Kind: alarms.Cleared, At: 6 * minute, ActiveSince: minute}},
		r.event("check", alarming.Check{On: low.On}, 6*minute))
	assert.Nil(t, r.s, "the alarming workflow is over")
}

// A snooze ends while no alarm is active, and the check that arrives as it ends has an urgent low. The alarming
// workflow does not end before it reads the check, so the urgent low starts.
func TestCheckAsTheLastSnoozeEndsIsNotLost(t *testing.T) {
	r := newRun(t)
	low := alarming.Check{On: []alarms.Type{alarms.UrgentLow}, Active: []alarms.Type{alarms.UrgentLow}}
	r.event("snooze", alarming.Snooze{Types: low.On, Until: 30 * minute, Reason: alarms.BySite}, 0)
	assert.Nil(t, r.event("check", alarming.Check{On: low.On}, 10*minute))
	assert.Equal(t, "snoozing", r.state())
	assert.Equal(t, []alarming.Push{{Type: alarms.UrgentLow, Kind: alarms.Started, At: 30 * minute, ActiveSince: 30 * minute}}, r.event("check", low, 30*minute))
	assert.Equal(t, "alarming", r.state())
}

// The definition loads, which the server needs before it can step an alarming workflow, and each wait on a time ends
// it, so no timer moves the alarms
func TestMachineLoads(t *testing.T) {
	m, err := alarming.Machine()
	require.NoError(t, err)
	assert.Equal(t, "alarming", m.Definition.Name)
	for id, state := range m.Definition.States {
		if state.Then != "" {
			assert.True(t, m.Definition.States[state.Then].End, "%s waits on a time to a state that does not end", id)
		}
	}
}

// random is about one in every n of types, in their order
func random(rnd *rand.Rand, types []alarms.Type, n int) []alarms.Type {
	var some []alarms.Type
	for _, t := range types {
		if rnd.IntN(n) == 0 {
			some = append(some, t)
		}
	}
	return some
}

// An urgent low pushes, repeats, is snoozed, pushes again when its snooze ends, and clears, which ends the alarming
// workflow. Each step says why it moved each machine, and the periods are what a page shows.
func TestAlarmingOfAnUrgentLow(t *testing.T) {
	r := newRun(t)
	low := func(active bool) alarming.Check {
		c := alarming.Check{On: []alarms.Type{alarms.UrgentLow}, Vars: map[alarms.Type]sugarql.Vars{alarms.UrgentLow: {"urgent_low": 55.0}}}
		if active {
			c.Active = []alarms.Type{alarms.UrgentLow}
		}
		return c
	}
	assert.Nil(t, r.event("check", low(false), 0), "no alarm is active, so no alarming workflow opens")
	assert.Nil(t, r.s)

	assert.Equal(t, []alarming.Push{{Type: alarms.UrgentLow, Kind: alarms.Started, At: minute, ActiveSince: minute}}, r.event("check", low(true), minute))
	assert.Nil(t, r.event("check", low(true), 3*minute), "it repeats only after 5 minutes")
	assert.Equal(t, []alarming.Push{{Type: alarms.UrgentLow, Kind: alarms.Repeated, At: 6 * minute, ActiveSince: minute}}, r.event("check", low(true), 6*minute))
	r.event("snooze", alarming.Snooze{Types: []alarms.Type{alarms.UrgentLow}, Until: 37 * minute, Reason: alarms.BySite}, 7*minute)
	assert.Nil(t, r.event("check", low(true), 8*minute))
	assert.Equal(t, []alarming.Push{{Type: alarms.UrgentLow, Kind: alarms.Repeated, At: 38 * minute, ActiveSince: minute}}, r.event("check", low(true), 38*minute))
	assert.Equal(t, []alarming.Push{{Type: alarms.UrgentLow, Kind: alarms.Cleared, At: 40 * minute, ActiveSince: minute}}, r.event("check", low(false), 40*minute))
	assert.Nil(t, r.s, "the alarming workflow is over")

	assert.Equal(t, []string{
		"1970-01-01 00:01:00: the start moved to starting, as the workflow started",
		"1970-01-01 00:01:00: starting moved to asked, as the answer to \"Does it go on from a workflow before it?\" is no: it is new",
		"1970-01-01 00:01:00: asked moved to check, as the event check",
		"1970-01-01 00:01:00: check moved to alert, as the answer to \"Does an alarm need a push?\" is yes: urgent_low inactive to alerting by rule",
		"1970-01-01 00:01:00: alert moved to any_alerting, as it is done: urgent_low started",
		"1970-01-01 00:01:00: any_alerting moved to alarming, as the answer to \"Does an alarm alert?\" is yes: urgent_low alerts",
		"1970-01-01 00:01:00: sent push (2.0)",
		"1970-01-01 00:03:00: alarming moved to check, as the event check",
		"1970-01-01 00:03:00: check moved to any_alerting, as the answer to \"Does an alarm need a push?\" is no",
		"1970-01-01 00:03:00: any_alerting moved to alarming, as the answer to \"Does an alarm alert?\" is yes: urgent_low alerts",
		"1970-01-01 00:06:00: alarming moved to check, as the event check",
		"1970-01-01 00:06:00: check moved to alert, as the answer to \"Does an alarm need a push?\" is yes: urgent_low alerting to alerting by repeat",
		"1970-01-01 00:06:00: alert moved to any_alerting, as it is done: urgent_low repeated",
		"1970-01-01 00:06:00: any_alerting moved to alarming, as the answer to \"Does an alarm alert?\" is yes: urgent_low alerts",
		"1970-01-01 00:06:00: sent push (4.0)",
		"1970-01-01 00:07:00: alarming moved to snooze, as the event snooze",
		"1970-01-01 00:07:00: snooze moved to check, as it is done: the urgent_low snooze by site",
		"1970-01-01 00:07:00: check moved to any_alerting, as the answer to \"Does an alarm need a push?\" is no: urgent_low alerting to snoozed by snooze",
		"1970-01-01 00:07:00: any_alerting moved to any_snoozed, as the answer to \"Does an alarm alert?\" is no",
		"1970-01-01 00:07:00: any_snoozed moved to snoozing, as the answer to \"Is an alarm snoozed?\" is yes: urgent_low is snoozed until 1970-01-01 00:37:00",
		"1970-01-01 00:08:00: snoozing moved to check, as the event check",
		"1970-01-01 00:08:00: check moved to any_alerting, as the answer to \"Does an alarm need a push?\" is no",
		"1970-01-01 00:08:00: any_alerting moved to any_snoozed, as the answer to \"Does an alarm alert?\" is no",
		"1970-01-01 00:08:00: any_snoozed moved to snoozing, as the answer to \"Is an alarm snoozed?\" is yes: urgent_low is snoozed until 1970-01-01 00:37:00",
		"1970-01-01 00:38:00: snoozing moved to check, as the event check",
		"1970-01-01 00:38:00: check moved to alert, as the answer to \"Does an alarm need a push?\" is yes: the urgent_low snooze expired, urgent_low snoozed to alerting by snooze",
		"1970-01-01 00:38:00: alert moved to any_alerting, as it is done: urgent_low repeated",
		"1970-01-01 00:38:00: any_alerting moved to alarming, as the answer to \"Does an alarm alert?\" is yes: urgent_low alerts",
		"1970-01-01 00:38:00: sent push (7.0)",
		"1970-01-01 00:40:00: alarming moved to check, as the event check",
		"1970-01-01 00:40:00: check moved to alert, as the answer to \"Does an alarm need a push?\" is yes: urgent_low alerting to inactive by rule",
		"1970-01-01 00:40:00: alert moved to any_alerting, as it is done: urgent_low cleared",
		"1970-01-01 00:40:00: any_alerting moved to any_snoozed, as the answer to \"Does an alarm alert?\" is no",
		"1970-01-01 00:40:00: any_snoozed moved to over, as the answer to \"Is an alarm snoozed?\" is no",
		"1970-01-01 00:40:00: sent push (8.0)",
	}, r.lines)
	last := r.records[len(r.records)-1].Effects[0]
	require.Equal(t, "push", last.Name)
	assert.Equal(t, 100*minute, *last.ExpiresAt, "a cleared push expires after an hour")
}

// A snooze from the alarm banner before an alarm is active opens an alarming workflow, so the alarm starts as snoozed,
// with no push, and pushes as it starts when its snooze ends
func TestSnoozeBeforeTheAlarm(t *testing.T) {
	r := newRun(t)
	high := alarming.Check{On: []alarms.Type{alarms.High}, Active: []alarms.Type{alarms.High}, Vars: map[alarms.Type]sugarql.Vars{alarms.High: {"high": 180.0}}}
	assert.Nil(t, r.event("snooze", alarming.Snooze{Types: []alarms.Type{alarms.High}, Until: 60 * minute, Reason: alarms.BySite}, 0))
	require.NotNil(t, r.s, "the snooze opened an alarming workflow")
	assert.Nil(t, r.event("check", high, 10*minute))
	assert.Equal(t, []alarming.Push{{Type: alarms.High, Kind: alarms.Started, At: 61 * minute, ActiveSince: 10 * minute}}, r.event("check", high, 61*minute))

	until, ended := int64(60*minute), int64(61*minute)
	assert.Equal(t, []alarming.Period{
		{Type: alarms.High, Snooze: true, State: "snoozed", Reason: alarms.BySite, StartedAt: 0, EndedAt: &until, EndedBy: alarms.Expired, Until: until},
		{Type: alarms.High, State: "snoozed", Reason: alarms.ByRule, StartedAt: 10 * minute, EndedAt: &ended, EndedBy: alarms.BySnooze, Vars: sugarql.Vars{"high": 180.0}},
		{Type: alarms.High, State: "alerting", Reason: alarms.BySnooze, StartedAt: 61 * minute, Vars: sugarql.Vars{"high": 180.0}},
	}, r.s.Context.Periods)
}

// A Nightscout ack snoozes only the alarms that alert, so the low that the urgent low quiets is not snoozed, and a
// snooze that snoozes nothing of an alarming workflow it opened ends it
func TestNightscoutAckSnoozesOnlyAlerting(t *testing.T) {
	r := newRun(t)
	ack := alarming.Snooze{Types: []alarms.Type{alarms.UrgentLow, alarms.Low}, Until: 30 * minute, Reason: alarms.ByNightscout, OnlyAlerting: true}
	r.event("snooze", ack, 0)
	assert.Nil(t, r.s, "nothing alerts, so the ack snoozes nothing, and the alarming workflow it opened is over")

	both := []alarms.Type{alarms.UrgentLow, alarms.Low}
	r.event("check", alarming.Check{On: both, Active: both}, minute)
	r.event("snooze", ack, 2*minute)
	snoozes := r.s.Context.Machines.Snoozes
	assert.Equal(t, alarms.Asleep, snoozes[alarms.UrgentLow].State)
	assert.NotContains(t, snoozes, alarms.Low)
}

// An alarming workflow that never ends keeps its newest periods, so its context fits its column
func TestAlarmingKeepsItsNewestPeriods(t *testing.T) {
	r := newRun(t)
	vars := map[alarms.Type]sugarql.Vars{}
	for _, t := range alarms.Types {
		vars[t] = sugarql.Vars{"device": strings.Repeat("d", 241)}
	}
	for i := range int64(300) {
		active := alarms.Types[:1+i%int64(len(alarms.Types))]
		r.event("check", alarming.Check{On: alarms.Types, Active: append([]alarms.Type{alarms.UrgentLow}, active...), Vars: vars}, i*minute)
	}
	require.NotNil(t, r.s)
	assert.Len(t, r.s.Context.Periods, 30)
}

// A check opens an alarming workflow only with an alarm that is on and active, and a held check only with the device
// battery
func TestOpens(t *testing.T) {
	assert.False(t, alarming.Opens(alarming.Check{On: []alarms.Type{alarms.Low}}))
	assert.False(t, alarming.Opens(alarming.Check{Active: []alarms.Type{alarms.Low}}))
	assert.True(t, alarming.Opens(alarming.Check{On: []alarms.Type{alarms.Low}, Active: []alarms.Type{alarms.Low}}))
	assert.False(t, alarming.Opens(alarming.Check{On: []alarms.Type{alarms.Low}, Active: []alarms.Type{alarms.Low}, Held: true}))
	assert.True(t, alarming.Opens(alarming.Check{On: []alarms.Type{alarms.DeviceBattery}, Active: []alarms.Type{alarms.DeviceBattery}, Held: true}))
}

// A step keeps each transition in its record, as the pages read them: the alarm that started, with its rule and
// settings and its push, then its snooze, and the alarm snoozed by it. Each step keeps its notify in the context, which
// tells of the alarms that moved since the last, as they are now.
func TestTransitionsAndNotify(t *testing.T) {
	r := newRun(t)
	low := alarming.Check{On: []alarms.Type{alarms.UrgentLow}, Active: []alarms.Type{alarms.UrgentLow},
		Vars: map[alarms.Type]sugarql.Vars{alarms.UrgentLow: {"urgent_low": 55.0}}}
	var notifies []alarming.Notify
	r.event("check", low, minute)
	notifies = append(notifies, *r.s.Context.Notify)
	r.event("snooze", alarming.Snooze{Types: []alarms.Type{alarms.UrgentLow}, Until: 31 * minute, Reason: alarms.BySite}, 2*minute)
	notifies = append(notifies, *r.s.Context.Notify)
	r.event("check", low, 3*minute)
	assert.Nil(t, r.s.Context.Notify, "nothing moved, so the step tells nothing")

	var transitions []alarming.Transition
	for _, rec := range r.records {
		for _, move := range rec.Moves {
			var moved []alarming.Transition
			if move.Details != nil {
				require.NoError(t, json.Unmarshal(move.Details, &moved))
			}
			transitions = append(transitions, moved...)
		}
	}
	assert.Equal(t, []alarming.Transition{
		{Type: alarms.UrgentLow, From: "inactive", To: "alerting", Reason: alarms.ByRule, At: minute, Rule: "last(glucose) < $urgent_low",
			Vars: sugarql.Vars{"urgent_low": 55.0}, Push: alarms.Started},
		{Type: alarms.UrgentLow, Snooze: true, From: "awake", To: "snoozed", Reason: alarms.BySite, At: 2 * minute, Until: 31 * minute},
		{Type: alarms.UrgentLow, From: "alerting", To: "snoozed", Reason: alarms.BySnooze, At: 2 * minute},
	}, transitions)
	until := 31 * minute
	assert.Equal(t, []alarming.Notify{
		{Alarms: []alarming.NotifyAlarm{{Type: alarms.UrgentLow, From: alarms.Inactive, State: alarms.Alerting}},
			Notifications: []alarms.Notification{{Type: alarms.UrgentLow, Kind: alarms.Started, At: minute}}, Alerting: []alarms.Type{alarms.UrgentLow}},
		{Alarms: []alarming.NotifyAlarm{{Type: alarms.UrgentLow, From: alarms.Alerting, State: alarms.Snoozed, SnoozedUntil: &until}},
			WasAlerting: []alarms.Type{alarms.UrgentLow}},
	}, notifies)
}
