// Package alarming is the alarming workflow (alarming.yaml): the alarms and the snoozes of one identity, from when an
// alarm becomes active or is snoozed, until none is. Its tasks move the machines of utils/alarms, kept in the
// workflow's context, so a check of an alarming workflow does what a check of the alarms DB does. The snoozes are in
// the same context as the alarms, so one step both wakes a snooze and starts the alarm that it stopped.
package alarming

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/settings"
	"nighttroop.t1d.nz/utils/sugarql"
	"nighttroop.t1d.nz/utils/workflow"
)

//go:embed alarming.yaml
var yml []byte

// Alarming is the context of an alarming workflow: the machines of utils/alarms, and each period of a machine in a
// state that is not inactive or awake, which the pages show with no other table
type Alarming struct {
	Machines alarms.Machines `json:"machines"`
	Periods  []Period        `json:"periods"`
}

// Period is a machine in a state from StartedAt until EndedAt, if it ended: why it went to the state and why it left
// it. Repeats are the pushes of an alerting alarm after it started. Vars are an alarm's settings as its rule had them.
type Period struct {
	Type      alarms.Type   `json:"type"`
	Snooze    bool          `json:"snooze,omitempty"`
	State     string        `json:"state"`
	Reason    alarms.Reason `json:"reason"`
	StartedAt int64         `json:"started_at"`
	EndedAt   *int64        `json:"ended_at,omitempty"`
	EndedBy   alarms.Reason `json:"ended_by,omitempty"`
	Until     int64         `json:"until,omitempty"`
	Repeats   int           `json:"repeats,omitempty"`
	Vars      sugarql.Vars  `json:"vars,omitempty"`
}

// Check is the payload of a check: the alarms that are on, those whose rule is true now, their settings, and the
// alarms.Input flags
type Check struct {
	On         []alarms.Type                `json:"on"`
	Active     []alarms.Type                `json:"active"`
	Vars       map[alarms.Type]sugarql.Vars `json:"vars,omitempty"`
	WakeUrgent bool                         `json:"wake_urgent,omitempty"`
	Silent     bool                         `json:"silent,omitempty"`
	Held       bool                         `json:"held,omitempty"`
}

// Snooze is the payload of a snooze. OnlyAlerting snoozes only those of Types that alert now, as a Nightscout ack does.
type Snooze struct {
	Types        []alarms.Type `json:"types"`
	Until        int64         `json:"until"`
	Reason       alarms.Reason `json:"reason"`
	OnlyAlerting bool          `json:"only_alerting,omitempty"`
}

// Push is the payload of a push: a notification of utils/alarms
type Push struct {
	Type alarms.Type `json:"type"`
	Kind alarms.Kind `json:"kind"`
	At   int64       `json:"at"`
}

const (
	// clearedExpires is how long a cleared push can be sent, and the others can be sent for their repeat and this
	// (docs/alarms.md)
	clearedExpires = time.Hour
	sendTime       = 2 * time.Minute
	// maxPeriods is how many periods an alarming workflow keeps: the oldest that ended go first, and its records still
	// have them
	maxPeriods = 40
	// maxVars is the longest a period's vars are as JSON, as a device name is the person's
	maxVars = 256
)

// Opens is whether a check of an identity with no open alarming workflow starts one: an alarm on whose rule is true. A
// held check keeps each alarm of the readings as it is, inactive with no alarming workflow, so only the device battery
// can open it.
func Opens(c Check) bool {
	return slices.ContainsFunc(c.Active, func(t alarms.Type) bool {
		return slices.Contains(c.On, t) && (!c.Held || t == alarms.DeviceBattery)
	})
}

// Machine is the alarming workflow with its tasks
func Machine() (*workflow.Machine[Alarming], error) {
	return workflow.Load(yml, workflow.Funcs[Alarming]{Tasks: map[string]workflow.Task[Alarming]{"check": check, "snooze": snooze}})
}

// check steps the machines by a check, as utils/alarms does, keeps the periods of each transition, and pushes each
// notification
func check(a *Alarming, in workflow.Input) (workflow.Result, error) {
	var c Check
	if err := json.Unmarshal(in.Payload, &c); err != nil {
		return workflow.Result{}, err
	}
	input := alarms.Input{Active: map[alarms.Type]bool{}, Now: in.At, WakeUrgent: c.WakeUrgent, Silent: c.Silent, Held: c.Held}
	for _, alarm := range alarms.Every(settings.SettingsValues{}) {
		if slices.Contains(c.On, alarm.Type()) {
			input.Alarms = append(input.Alarms, alarm)
		}
	}
	for _, t := range c.Active {
		input.Active[t] = true
	}
	r, err := alarms.Step(a.Machines, input)
	if err != nil {
		return workflow.Result{}, err
	}
	a.Machines = r.Machines
	var changes []string
	for _, tr := range r.SnoozeTransitions {
		a.move(tr.Type, true, string(tr.To), tr.Reason, tr.At, tr.Until, nil)
		changes = append(changes, fmt.Sprintf("the %s snooze %s", tr.Type, tr.Reason))
	}
	for _, tr := range r.AlarmTransitions {
		a.move(tr.Type, false, string(tr.To), tr.Reason, tr.At, 0, c.Vars[tr.Type])
		changes = append(changes, fmt.Sprintf("%s %s to %s by %s", tr.Type, tr.From, tr.To, tr.Reason))
	}
	var sends []workflow.Send
	for _, n := range r.Notifications {
		expires := time.Duration(n.Type.RepeatMs())*time.Millisecond + sendTime
		if n.Kind == alarms.Cleared {
			expires = clearedExpires
		}
		sends = append(sends, workflow.Send{Effect: "push", Payload: Push{Type: n.Type, Kind: n.Kind, At: n.At}, Expires: expires})
	}
	return workflow.Result{Outcome: a.outcome(), Reason: strings.Join(changes, ", "), Sends: sends}, nil
}

// snooze snoozes the alarms of a snooze, as utils/alarms does. The next check moves the alarms.
func snooze(a *Alarming, in workflow.Input) (workflow.Result, error) {
	var s Snooze
	if err := json.Unmarshal(in.Payload, &s); err != nil {
		return workflow.Result{}, err
	}
	var snoozed []string
	for _, t := range s.Types {
		if s.OnlyAlerting && a.Machines.Alarms[t].State != alarms.Alerting {
			continue
		}
		machine, tr, err := a.Machines.Snooze(t, in.At, s.Until, s.Reason)
		if err != nil {
			return workflow.Result{}, err
		}
		if a.Machines.Snoozes == nil {
			a.Machines.Snoozes = map[alarms.Type]alarms.SnoozeMachine{}
		}
		a.Machines.Snoozes[t] = machine
		a.move(t, true, string(tr.To), tr.Reason, tr.At, tr.Until, nil)
		snoozed = append(snoozed, string(t))
	}
	return workflow.Result{Outcome: a.outcome(), Reason: fmt.Sprintf("snoozed %v by %s", snoozed, s.Reason)}, nil
}

// move keeps a transition of a machine: it ends the machine's open period, and starts one for a state that is not
// inactive or awake. An alarm that repeats stays in its period.
func (a *Alarming) move(t alarms.Type, isSnooze bool, to string, reason alarms.Reason, at, until int64, vars sugarql.Vars) {
	open := slices.IndexFunc(a.Periods, func(p Period) bool { return p.Type == t && p.Snooze == isSnooze && p.EndedAt == nil })
	if open >= 0 && reason == alarms.ByRepeat {
		a.Periods[open].Repeats++
		return
	} else if open >= 0 {
		a.Periods[open].EndedAt, a.Periods[open].EndedBy = &at, reason
	}
	if to == string(alarms.Inactive) || to == string(alarms.Awake) {
		return
	}
	if packed, _ := json.Marshal(vars); len(packed) > maxVars {
		vars = nil
	}
	a.Periods = append(a.Periods, Period{Type: t, Snooze: isSnooze, State: to, Reason: reason, StartedAt: at, Until: until, Vars: vars})
	for len(a.Periods) > maxPeriods {
		ended := slices.IndexFunc(a.Periods, func(p Period) bool { return p.EndedAt != nil })
		if ended < 0 {
			break
		}
		a.Periods = slices.Delete(a.Periods, ended, ended+1)
	}
}

// outcome is over when no alarm is active and no alarm is snoozed, so a new alarming workflow starts as the machines'
// zero state: an alarm that starts from inactive always pushes, so it needs no time from the alarming workflow before
func (a *Alarming) outcome() string {
	for _, m := range a.Machines.Alarms {
		if m.State != alarms.Inactive {
			return "open"
		}
	}
	for _, s := range a.Machines.Snoozes {
		if s.State == alarms.Asleep {
			return "open"
		}
	}
	return "over"
}
