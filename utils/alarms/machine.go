package alarms

import (
	"cmp"
	_ "embed"
	"fmt"
	"maps"
	"slices"

	"github.com/grahamjenson/nighttroop/modules/statemachine"
)

// State is where an alarm machine is: each alarm of each person is one (docs/alarms.md)
type State string

const (
	// Inactive is an alarm whose rule is false, or that is off
	Inactive State = "inactive"
	// Alerting is an alarm whose rule is true that nothing stops, so its person hears it
	Alerting State = "alerting"
	// Snoozed is an alarm whose rule is true that its person snoozed
	Snoozed State = "snoozed"
	// Quiet is an alarm whose rule is true while the louder alarm that quiets it is active too
	Quiet State = "quiet"
)

// SnoozeState is where a snooze machine is: each alarm of each person has one
type SnoozeState string

const (
	// Awake is an alarm that is not snoozed
	Awake SnoozeState = "awake"
	// Asleep is an alarm snoozed until its snooze's until
	Asleep SnoozeState = "snoozed"
)

// Reason is why a machine went to a state
type Reason string

const (
	// ByRule is an alarm's rule becoming true, or false
	ByRule Reason = "rule"
	// ByOff is an alarm, or its person, being turned off while it was active
	ByOff Reason = "off"
	// BySnooze is a snooze of the alarm starting or ending
	BySnooze Reason = "snooze"
	// ByLouder is the louder alarm that quiets an alarm starting or stopping
	ByLouder Reason = "louder"
	// ByRepeat is an alerting alarm notifying again
	ByRepeat Reason = "repeat"
	// BySite and ByNightscout are a person snoozing an alarm, from the alarm banner or a Nightscout ack
	BySite       Reason = "site"
	ByNightscout Reason = "nightscout"
	// Expired is a snooze reaching its until
	Expired Reason = "expired"
	// Woken is a snooze ended by an urgent alarm of its side starting (Input.WakeUrgent)
	Woken Reason = "woken"
)

//go:embed alarm_states.yaml
var alarmStatesYML []byte

//go:embed snooze_states.yaml
var snoozeStatesYML []byte

// Alarms are the states of an alarm machine and the moves between them (alarm_states.yaml), and Snoozes those of a
// snooze machine (snooze_states.yaml). Step and Snooze ask them for each move. Only an alerting alarm goes to the
// state it is in, as it repeats, and only a snoozed snooze, as a new snooze takes the place of one not ended.
var (
	Alarms  = statemachine.MustLoad(alarmStatesYML)
	Snoozes = statemachine.MustLoad(snoozeStatesYML)
)

// change is an error unless the machine has a move from one state to the other
func change[S ~string](m *statemachine.Machine, from, to S) error {
	_, err := m.Change(string(from), string(to))
	return err
}

// AlarmMachine is an alarm machine's state, all times in milliseconds. The zero one is inactive, and never notified.
type AlarmMachine struct {
	State State `json:"state"`
	// Since is when it went to its state
	Since int64 `json:"since"`
	// ActiveSince is when the alarm last became active, or 0 while it is inactive
	ActiveSince int64 `json:"active_since"`
	// NotifiedAt is when it last started or repeated. One at or after ActiveSince is of the alarm as it is active now:
	// its person was told of it, so its next notification is a repeat, or its clear.
	NotifiedAt int64 `json:"notified_at"`
}

// SnoozeMachine is a snooze machine's state, all times in milliseconds. The zero one is awake.
type SnoozeMachine struct {
	State SnoozeState `json:"state"`
	// Since is when it went to its state
	Since int64 `json:"since"`
	// Until is when a snooze ends, if nothing ends it first
	Until int64 `json:"until"`
}

// Machines are a person's alarm and snooze machines, by type. One not in them is in its zero state.
type Machines struct {
	Alarms  map[Type]AlarmMachine  `json:"alarms"`
	Snoozes map[Type]SnoozeMachine `json:"snoozes"`
}

// Known is whether the code knows the state. A later version of the server, or a damaged row, can leave one it does not.
func (s State) Known() bool {
	_, known := Alarms.States[string(s)]
	return known
}

// Active is whether an alarm in the state has a true rule, as its machine's trait says. One the code does not know is not.
func (s State) Active() bool { return Alarms.Has(string(s), "active") }

// Heard is whether an alarm in the state is heard by its identity, so it pushes as it starts and repeats, as its
// machine's trait says. One the code does not know is not.
func (s State) Heard() bool { return Alarms.Has(string(s), "heard") }

// StopsAlarm is whether a snooze in the state stops its alarm alerting while the alarm's rule is true, as its machine's
// trait says. One the code does not know does not.
func (s SnoozeState) StopsAlarm() bool { return Snoozes.Has(string(s), "stops_alarm") }

// alarm is the alarm machine of a type. One with no state, or one the code does not know, is in its start, inactive,
// so a check moves it on from there, and is not stopped by it. It keeps when it last notified.
func (m Machines) alarm(t Type) AlarmMachine {
	machine := m.Alarms[t]
	if !machine.State.Known() {
		machine = AlarmMachine{State: State(Alarms.Start), NotifiedAt: machine.NotifiedAt}
	}
	return machine
}

// snooze is the snooze machine of a type. One with no state, or one the code does not know, is in its start, awake.
func (m Machines) snooze(t Type) SnoozeMachine {
	machine := m.Snoozes[t]
	if _, known := Snoozes.States[string(machine.State)]; !known {
		machine = SnoozeMachine{State: SnoozeState(Snoozes.Start)}
	}
	return machine
}

// AlarmTransition is an alarm machine going from one state to another at a time, and why. Alarm is the alarm, as
// its settings were, while it is on. Push is the notification it sends, if it sends one.
type AlarmTransition struct {
	Type     Type
	From, To State
	Reason   Reason
	At       int64
	Alarm    Alarm
	Push     *Notification
}

// SnoozeTransition is a snooze machine going from one state to another at a time, and why. Until is a snooze's end.
type SnoozeTransition struct {
	Type     Type
	From, To SnoozeState
	Reason   Reason
	At       int64
	Until    int64
}

// Input is what a step knows besides the machines
type Input struct {
	// Alarms are the person's alarms turned on
	Alarms []Alarm
	// Active is whether each alarm's rule is true now (Rules)
	Active map[Type]bool
	Now    int64
	// WakeUrgent ends the snoozes of an urgent alarm's side when it starts (wakes)
	WakeUrgent bool
	// Silent sends no notification, for a person turned off or gone
	Silent bool
	// Held is that the rules were asked of a backlog of old readings that still arrives, so they are not known yet:
	// each alarm of the readings stays active, or inactive, as it is. It does not start or clear.
	Held bool
}

// Result is what a step did
type Result struct {
	// Machines are the machines after it
	Machines Machines
	// AlarmTransitions and SnoozeTransitions are each transition, which the caller writes with Machines
	AlarmTransitions  []AlarmTransition
	SnoozeTransitions []SnoozeTransition
	// Notifications are the pushes of the alarm transitions
	Notifications []Notification
	// Active are the alarms not inactive, and Alerting those alerting, as Types orders them
	Active, Alerting []Type
}

// urgentOf is the urgent alarm of each alarm's side, which ends its snoozes as it starts (Input.WakeUrgent)
var urgentOf = map[Type]Type{UrgentLow: UrgentLow, Low: UrgentLow, PredictedLow: UrgentLow, FastDrop: UrgentLow,
	UrgentHigh: UrgentHigh, High: UrgentHigh, FastRise: UrgentHigh}

// Step moves a person's machines to their states now: first each snooze that ends, then each alarm, the louder first.
// An alarm whose rule is true is quiet while the louder alarm that quiets it is active too, else snoozed while its
// snooze is, else alerting. An alarm that notified clears as it goes to inactive, so what its person was last told of
// an alerting alarm must never be that it cleared: an alarm notifies as it goes to alerting if it has not notified
// since it became active, however short a time before that it notified, and as the louder alarm that quieted it stops,
// which clears in the same step. Only the repeat of an alarm that stays alerting, or whose snooze ends, waits until
// its repeat has passed since it last notified. While the step is held (Input.Held), an alarm of the readings stays
// active or inactive whatever its rule says: it repeats, and is snoozed, quieted and turned off, as one whose rule
// did not change.
func Step(m Machines, in Input) (Result, error) {
	r := Result{Machines: Machines{Alarms: maps.Clone(m.Alarms), Snoozes: maps.Clone(m.Snoozes)}}
	if r.Machines.Alarms == nil {
		r.Machines.Alarms = map[Type]AlarmMachine{}
	}
	if r.Machines.Snoozes == nil {
		r.Machines.Snoozes = map[Type]SnoozeMachine{}
	}
	on := map[Type]Alarm{}
	for _, alarm := range in.Alarms {
		on[alarm.Type()] = alarm
	}
	active := func(t Type) bool {
		if in.Held && t != DeviceBattery {
			return on[t] != nil && m.alarm(t).State.Active()
		}
		return on[t] != nil && in.Active[t]
	}

	for _, t := range Types {
		s := m.snooze(t)
		if !s.State.StopsAlarm() {
			continue
		}
		var err error
		if in.Now >= s.Until {
			err = r.toSnooze(t, s, Awake, Expired, s.Until, 0)
		} else if urgent := urgentOf[t]; in.WakeUrgent && active(urgent) && s.Since < cmp.Or(m.alarm(urgent).ActiveSince, in.Now) {
			err = r.toSnooze(t, s, Awake, Woken, in.Now, 0)
		}
		if err != nil {
			return Result{}, err
		}
	}

	for _, t := range Types {
		alarm, last := on[t], m.alarm(t)
		to := Inactive
		switch {
		case !active(t):
		case active(alarm.QuietedBy()):
			to = Quiet
		case r.Machines.snooze(t).State.StopsAlarm():
			to = Snoozed
		default:
			to = Alerting
		}
		next, push := last, (*Notification)(nil)
		notifiedSinceActive := last.ActiveSince != 0 && last.NotifiedAt >= last.ActiveSince
		if !to.Active() {
			if last.State.Active() && notifiedSinceActive && !in.Silent {
				push = &Notification{Type: t, Kind: Cleared, At: in.Now}
			}
			next.ActiveSince = 0
		} else if !last.State.Active() {
			next.ActiveSince = in.Now
		}
		if to.Heard() {
			kind := Started
			if last.State.Active() && notifiedSinceActive {
				kind = Repeated
			}
			if kind == Started || last.State == Quiet || in.Now-last.NotifiedAt >= alarm.RepeatMs() {
				push, next.NotifiedAt = &Notification{Type: t, Kind: kind, At: in.Now}, in.Now
			}
		}
		if to == last.State && push == nil {
			continue
		}
		if err := change(Alarms, last.State, to); err != nil {
			return Result{}, fmt.Errorf("%s: %w", t, err)
		}
		next.State, next.Since = to, in.Now
		r.Machines.Alarms[t] = next
		r.AlarmTransitions = append(r.AlarmTransitions, AlarmTransition{Type: t, From: last.State, To: to,
			Reason: reasonOf(last.State, to, alarm != nil), At: in.Now, Alarm: alarm, Push: push})
		if push != nil {
			r.Notifications = append(r.Notifications, *push)
		}
	}

	for _, t := range Types {
		if state := r.Machines.alarm(t).State; state.Active() {
			r.Active = append(r.Active, t)
			if state.Heard() {
				r.Alerting = append(r.Alerting, t)
			}
		}
	}
	return r, nil
}

// reasonOf is why an alarm machine goes from one state to another, as Step moves it
func reasonOf(from, to State, on bool) Reason {
	switch {
	case !to.Active() && !on:
		return ByOff
	case !to.Active() || !from.Active():
		return ByRule
	case from == to:
		return ByRepeat
	case from == Quiet || to == Quiet:
		return ByLouder
	}
	return BySnooze
}

// toSnooze moves a snooze machine to a state at a time, keeping its transition
func (r *Result) toSnooze(t Type, last SnoozeMachine, to SnoozeState, reason Reason, at, until int64) error {
	if err := change(Snoozes, last.State, to); err != nil {
		return fmt.Errorf("%s snooze: %w", t, err)
	}
	r.Machines.Snoozes[t] = SnoozeMachine{State: to, Since: at, Until: until}
	r.SnoozeTransitions = append(r.SnoozeTransitions, SnoozeTransition{Type: t, From: last.State, To: to, Reason: reason, At: at, Until: until})
	return nil
}

// Snooze is a person snoozing an alarm from now until until, for at most MaxSnooze, as reason (BySite or
// ByNightscout) says, whether the alarm is active or not. A snooze takes the place of one not ended. It moves only the
// snooze machine: the next Step moves the alarm.
func (m Machines) Snooze(t Type, now, until int64, reason Reason) (SnoozeMachine, SnoozeTransition, error) {
	if !slices.Contains(Types, t) || (reason != BySite && reason != ByNightscout) {
		return SnoozeMachine{}, SnoozeTransition{}, fmt.Errorf("cannot snooze the alarm %q by %q", t, reason)
	}
	r := Result{Machines: Machines{Snoozes: map[Type]SnoozeMachine{}}}
	until = min(max(until, now), now+MaxSnooze.Milliseconds())
	if err := r.toSnooze(t, m.snooze(t), Asleep, reason, now, until); err != nil {
		return SnoozeMachine{}, SnoozeTransition{}, err
	}
	return r.Machines.Snoozes[t], r.SnoozeTransitions[0], nil
}
