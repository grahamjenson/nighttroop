package alarms

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/grahamjenson/nighttroop/modules/statemachine"
)

// stepper steps one person's machines, as the checker does, keeping the machines between steps
type stepper struct {
	t        *testing.T
	machines Machines
	alarms   []Alarm
	wake     bool
	silent   bool
	// held is that the next steps are held (Input.Held)
	held bool
}

// step is a check at minutes after start with the rules of the alarms listed true, and the transitions it made, as
// "low inactive>alerting rule started", the alarm transitions then the snooze ones as "low snooze snoozed>awake expired"
func (s *stepper) step(minutes int64, active ...Type) (Result, string) {
	s.t.Helper()
	rules := map[Type]bool{}
	for _, t := range active {
		rules[t] = true
	}
	r, err := Step(s.machines, Input{Alarms: s.alarms, Active: rules, Now: start + minutes*minute, WakeUrgent: s.wake, Silent: s.silent, Held: s.held})
	require.NoError(s.t, err)
	s.machines = r.Machines
	var items []string
	for _, tr := range r.SnoozeTransitions {
		items = append(items, fmt.Sprintf("%s snooze %s>%s %s", tr.Type, tr.From, tr.To, tr.Reason))
	}
	for _, tr := range r.AlarmTransitions {
		item := fmt.Sprintf("%s %s>%s %s", tr.Type, tr.From, tr.To, tr.Reason)
		if tr.Push != nil {
			item += " " + string(tr.Push.Kind)
		}
		items = append(items, item)
	}
	return r, strings.Join(items, ", ")
}

func (s *stepper) snooze(minutes int64, t Type, forMinutes int64) {
	s.machines = snooze(s.t, s.machines, t, start+minutes*minute, start+(minutes+forMinutes)*minute)
}

// Each change of an alarm is one transition, with its reason and its push
func TestStepTransitions(t *testing.T) {
	s := &stepper{t: t, alarms: []Alarm{UrgentLowAlarm{Mgdl: 56}, LowAlarm{Mgdl: 72}}}
	steps := []struct {
		minutes int64
		snooze  int64
		active  []Type
		want    string
	}{
		{minutes: 0, want: ""},
		{minutes: 5, active: []Type{Low}, want: "low inactive>alerting rule started"},
		{minutes: 10, active: []Type{Low}, want: ""},
		{minutes: 12, snooze: 10, active: []Type{Low}, want: "low alerting>snoozed snooze"},
		{minutes: 22, active: []Type{Low}, want: "low snooze snoozed>awake expired, low snoozed>alerting snooze repeated"},
		{minutes: 37, active: []Type{Low}, want: "low alerting>alerting repeat repeated"},
		{minutes: 40, active: []Type{Low, UrgentLow}, want: "urgent_low inactive>alerting rule started, low alerting>quiet louder"},
		{minutes: 45, active: []Type{Low}, want: "urgent_low alerting>inactive rule cleared, low quiet>alerting louder repeated"},
		{minutes: 52, active: []Type{Low}, want: ""},
		{minutes: 60, active: []Type{Low}, want: "low alerting>alerting repeat repeated"},
		{minutes: 62, want: "low alerting>inactive rule cleared"},
		{minutes: 63, active: []Type{Low}, want: "low inactive>alerting rule started"},
	}
	for _, step := range steps {
		if step.snooze > 0 {
			s.snooze(step.minutes, Low, step.snooze)
		}
		_, got := s.step(step.minutes, step.active...)
		require.Equal(t, step.want, got, "at %d minutes", step.minutes)
	}
}

// With wake when urgent, an urgent alarm ends the snoozes of its side made before it started; without, they stay
func TestStepWakeUrgent(t *testing.T) {
	for _, wake := range []bool{true, false} {
		t.Run(fmt.Sprint("wake ", wake), func(t *testing.T) {
			s := &stepper{t: t, wake: wake, alarms: []Alarm{UrgentLowAlarm{Mgdl: 56}, LowAlarm{Mgdl: 72}, HighAlarm{Mgdl: 180}}}
			s.step(0, Low)
			s.snooze(1, Low, 60)
			s.snooze(1, High, 60)
			s.step(1, Low)
			_, got := s.step(5, Low, UrgentLow)
			if wake {
				require.Equal(t, "low snooze snoozed>awake woken, urgent_low inactive>alerting rule started, low snoozed>quiet louder", got)
			} else {
				require.Equal(t, "urgent_low inactive>alerting rule started, low snoozed>quiet louder", got)
			}
			// The high is of the other side, so its snooze stays
			require.Equal(t, Asleep, s.machines.Snoozes[High].State)
			_, got = s.step(10, Low)
			if wake {
				require.Equal(t, "urgent_low alerting>inactive rule cleared, low quiet>alerting louder repeated", got)
			} else {
				require.Equal(t, "urgent_low alerting>inactive rule cleared, low quiet>snoozed louder", got)
			}
		})
	}
}

// A snooze made while the urgent alarm is active is not woken by it, but is by its next start
func TestStepWakeUrgentOnlyEndsSnoozesBeforeIt(t *testing.T) {
	s := &stepper{t: t, wake: true, alarms: []Alarm{UrgentHighAlarm{Mgdl: 270}}}
	s.step(0, UrgentHigh)
	s.snooze(1, UrgentHigh, 60)
	_, got := s.step(1, UrgentHigh)
	require.Equal(t, "urgent_high alerting>snoozed snooze", got)
	_, got = s.step(6, UrgentHigh)
	require.Equal(t, "", got)
	s.step(7)
	_, got = s.step(8, UrgentHigh)
	require.Equal(t, "urgent_high snooze snoozed>awake woken, urgent_high inactive>alerting rule started", got)
}

// An alarm turned off while active goes to inactive for that reason, and clears, but for a person turned off
func TestStepOff(t *testing.T) {
	for _, silent := range []bool{false, true} {
		s := &stepper{t: t, alarms: []Alarm{NoDataAlarm{Minutes: 20}}}
		s.step(0, NoData)
		s.alarms, s.silent = nil, silent
		_, got := s.step(1, NoData)
		want := "no_data alerting>inactive off cleared"
		if silent {
			want = "no_data alerting>inactive off"
		}
		require.Equal(t, want, got)
	}
}

// A snoozed alarm is active, but not alerting
func TestStepSnoozedIsActiveNotAlerting(t *testing.T) {
	s := &stepper{t: t, alarms: []Alarm{UrgentLowAlarm{Mgdl: 56}}}
	r, _ := s.step(1, UrgentLow)
	require.Equal(t, []Type{UrgentLow}, r.Alerting)
	s.snooze(2, UrgentLow, 3)
	r, _ = s.step(2, UrgentLow)
	require.Equal(t, []Type{UrgentLow}, r.Active)
	require.Empty(t, r.Alerting)
}

// A snooze is of a known alarm, by a person, for at most MaxSnooze, and takes the place of one not ended
func TestSnoozeMachine(t *testing.T) {
	_, _, err := Machines{}.Snooze("loud", start, start+minute, BySite)
	require.Error(t, err)
	_, _, err = Machines{}.Snooze(Low, start, start+minute, Expired)
	require.Error(t, err)
	machine, transition, err := Machines{}.Snooze(Low, start, start+48*60*minute, ByNightscout)
	require.NoError(t, err)
	require.Equal(t, SnoozeMachine{State: Asleep, Since: start, Until: start + MaxSnooze.Milliseconds()}, machine)
	require.Equal(t, SnoozeTransition{Type: Low, From: Awake, To: Asleep, Reason: ByNightscout, At: start, Until: machine.Until}, transition)
	_, transition, err = Machines{Snoozes: map[Type]SnoozeMachine{Low: machine}}.Snooze(Low, start+minute, start+2*minute, BySite)
	require.NoError(t, err)
	require.Equal(t, Asleep, transition.From)
}

// A machine goes only between the states that its state machine has a move between: an alarm to each other state, and
// to alerting from alerting as it repeats, and a snooze to snoozed from both states, and to awake from snoozed
func TestTheMachinesMoves(t *testing.T) {
	states := []State{Inactive, Alerting, Snoozed, Quiet}
	for _, from := range states {
		for _, to := range states {
			require.Equal(t, from != to || to == Alerting, change(Alarms, from, to) == nil, "%s to %s", from, to)
		}
		require.Equal(t, from != Inactive, from.Active(), from)
		require.Equal(t, from == Alerting, from.Heard(), from)
	}
	require.Equal(t, []string{"alerting"}, Alarms.With("heard"))
	require.Equal(t, []string{string(Inactive), string(Awake)}, []string{Alarms.Start, Snoozes.Start}, "the zero machines")
	require.Equal(t, "repeat", must(Alarms.Change("alerting", "alerting")))
	for _, from := range []SnoozeState{Awake, Asleep} {
		for _, to := range []SnoozeState{Awake, Asleep} {
			require.Equal(t, to == Asleep || from == Asleep, change(Snoozes, from, to) == nil, "%s to %s", from, to)
		}
		require.Equal(t, from == Asleep, from.StopsAlarm(), from)
	}
	require.Equal(t, []string{string(Asleep)}, Snoozes.With("stops_alarm"))
	require.ErrorIs(t, change(Alarms, Inactive, Inactive), statemachine.ErrNotAllowed)
	require.False(t, State("later").Known() || State("later").Active() || State("later").Heard() || SnoozeState("later").StopsAlarm())
}

func must(move string, err error) string {
	if err != nil {
		panic(err)
	}
	return move
}

// A machine in a state the code does not know, as a later version of the server or a damaged row can leave, is at rest:
// a check moves it on from there, and is not stopped by it, and it can be snoozed
func TestStepAnUnknownStateIsAtRest(t *testing.T) {
	s := &stepper{t: t, alarms: []Alarm{LowAlarm{Mgdl: 72}}}
	s.machines = Machines{Alarms: map[Type]AlarmMachine{Low: {State: "muted", Since: start, ActiveSince: start}},
		Snoozes: map[Type]SnoozeMachine{Low: {State: "dozing", Since: start, Until: start + 60*minute}}}
	_, got := s.step(1)
	require.Equal(t, "", got)
	_, got = s.step(2, Low)
	require.Equal(t, "low inactive>alerting rule started", got)
	s.machines.Alarms[Low] = AlarmMachine{State: "muted"}
	_, got = s.step(3)
	require.Equal(t, "", got)
	s.snooze(4, Low, 10)
	_, got = s.step(4, Low)
	require.Equal(t, "low inactive>snoozed rule", got)
}

// A held step, of a backlog of old readings that still arrives, starts and clears no alarm of the readings, whatever
// the rules say of the readings so far. An alarm that is active repeats, is snoozed and is turned off as before, and
// the device battery alarm, which is not of the readings, follows its rule.
func TestAHeldStepKeepsEachAlarmOfTheReadingsAsItIs(t *testing.T) {
	s := &stepper{t: t, alarms: []Alarm{UrgentLowAlarm{Mgdl: 56}, LowAlarm{Mgdl: 72}, FastDropAlarm{Mgdl: 30, Minutes: 15},
		NoDataAlarm{Minutes: 20}, DeviceBatteryAlarm{Percent: 20, Minutes: 30, Device: "phone"}}}
	steps := []struct {
		minutes int64
		held    bool
		snooze  int64
		active  []Type
		want    string
	}{
		// Nothing starts while held, but the device battery
		{minutes: 0, held: true, active: []Type{UrgentLow, Low, FastDrop, NoData, DeviceBattery}, want: "device_battery inactive>alerting rule started"},
		{minutes: 1, held: true, active: []Type{UrgentLow, DeviceBattery}, want: ""},
		// Nothing was active, so nothing clears
		{minutes: 2, held: true, active: []Type{DeviceBattery}, want: ""},
		// Not held, the urgent low starts at once
		{minutes: 3, active: []Type{UrgentLow, DeviceBattery}, want: "urgent_low inactive>alerting rule started"},
		// Held, it does not clear though its rule is false of the readings so far, and the low does not start
		{minutes: 4, held: true, active: []Type{Low, DeviceBattery}, want: ""},
		// It repeats while held, and is snoozed
		{minutes: 8, held: true, active: []Type{DeviceBattery}, want: "urgent_low alerting>alerting repeat repeated"},
		{minutes: 9, held: true, snooze: 2, active: []Type{DeviceBattery}, want: "urgent_low alerting>snoozed snooze"},
		{minutes: 11, held: true, active: []Type{DeviceBattery}, want: "urgent_low snooze snoozed>awake expired, urgent_low snoozed>alerting snooze"},
		// The device battery clears while held, as its rule says
		{minutes: 12, held: true, want: "device_battery alerting>inactive rule cleared"},
		// Not held, the urgent low clears
		{minutes: 13, want: "urgent_low alerting>inactive rule cleared"},
	}
	for _, step := range steps {
		if step.snooze > 0 {
			s.snooze(step.minutes, UrgentLow, step.snooze)
		}
		s.held = step.held
		_, got := s.step(step.minutes, step.active...)
		require.Equal(t, step.want, got, "at %d minutes", step.minutes)
	}

	// An alarm turned off while held goes to inactive
	s.held = false
	_, got := s.step(20, UrgentLow)
	require.Equal(t, "urgent_low inactive>alerting rule started", got)
	s.held, s.alarms = true, nil
	_, got = s.step(21, UrgentLow)
	require.Equal(t, "urgent_low alerting>inactive off cleared", got)
}
