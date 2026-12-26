// Package alarming is the alarming workflow (alarming.yaml): the alarms and the snoozes of one identity, from when an
// alarm becomes active or is snoozed, until none is. Its tasks move the machines of utils/alarms, kept in the
// workflow's context, so a check of an alarming workflow does what a check of alarms.Step does. The snoozes are in
// the same context as the alarms, so one step both wakes a snooze and starts the alarm that it stopped.
package alarming

import (
	"cmp"
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/grahamjenson/nighttroop/modules/sugarql"
	"github.com/grahamjenson/nighttroop/modules/workflow"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/settings"
)

//go:embed alarming.yaml
var yml []byte

// Alarming is the context of an alarming workflow: the machines of utils/alarms, the last check, which a snooze
// steps by, the pushes a step found for alert to send, and each period of a machine in a state that is not
// inactive or awake, which the pages show with no other table
type Alarming struct {
	Machines alarms.Machines `json:"machines"`
	Last     Check           `json:"last"`
	Pushes   []Push          `json:"pushes,omitempty"`
	Periods  []Period        `json:"periods"`
	// Moved are the transitions since the last notify, as a snooze's, which the check after it tells of
	Moved []Transition `json:"moved,omitempty"`
	// Alerting are the alarms alerting as the last notify told of them
	Alerting []alarms.Type `json:"alerting,omitempty"`
	// Notify is what the last step tells the identity's pages and Nightscout sockets, if anything: the runner's
	// OnMoved publishes it, once the step is kept (data/db)
	Notify *Notify `json:"notify,omitempty"`
	// Since is when the workflow started, in ms
	Since int64 `json:"since,omitempty"`
}

// Transition is a move of one alarm or snooze machine. A step keeps its transitions in its record, as its move's
// details (workflow.Result.Details): they are the alarm and snooze transitions that the pages read.
type Transition struct {
	Type   alarms.Type   `json:"type"`
	Snooze bool          `json:"snooze,omitempty"`
	From   string        `json:"from"`
	To     string        `json:"to"`
	Reason alarms.Reason `json:"reason"`
	At     int64         `json:"at"`
	// Until is when a snooze ends
	Until int64 `json:"until,omitempty"`
	// Rule and Vars are of an alarm that becomes active from inactive: its rule as text, and the settings that made
	// it true
	Rule string       `json:"rule,omitempty"`
	Vars sugarql.Vars `json:"vars,omitempty"`
	// Push is the notification the transition pushes, if it pushes one. NoPhone is that it was not pushed, as the
	// identity had no phone to push to.
	Push    alarms.Kind `json:"push,omitempty"`
	NoPhone bool        `json:"no_phone,omitempty"`
}

// Notify is the payload of a notify: each alarm that moved, as it is now, and the check as the Nightscout sockets
// take it
type Notify struct {
	Alarms        []NotifyAlarm         `json:"alarms,omitempty"`
	Notifications []alarms.Notification `json:"notifications,omitempty"`
	Alerting      []alarms.Type         `json:"alerting,omitempty"`
	WasAlerting   []alarms.Type         `json:"was_alerting,omitempty"`
}

// NotifyAlarm is an alarm whose machine, or whose snooze, moved: the state it was in and is in, and when its snooze
// ends, if it is snoozed
type NotifyAlarm struct {
	Type         alarms.Type  `json:"type"`
	From         alarms.State `json:"from"`
	State        alarms.State `json:"state"`
	SnoozedUntil *int64       `json:"snoozed_until,omitempty"`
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

// Check is the payload of a check: the alarms that are on, those whose rule is true now, their settings, the
// alarms.Input flags, and NoPhone: the identity has no phone to push to, so its alarms move with no push
type Check struct {
	On     []alarms.Type                `json:"on"`
	Active []alarms.Type                `json:"active"`
	Vars   map[alarms.Type]sugarql.Vars `json:"vars,omitempty"`
	// Rules are the rule of each alarm on, as text, by the identity's settings, which a transition from inactive keeps
	Rules      map[alarms.Type]string `json:"rules,omitempty"`
	WakeUrgent bool                   `json:"wake_urgent,omitempty"`
	Silent     bool                   `json:"silent,omitempty"`
	Held       bool                   `json:"held,omitempty"`
	NoPhone    bool                   `json:"no_phone,omitempty"`
}

// Snooze is the payload of a snooze. OnlyAlerting snoozes only those of Types that alert now, as a Nightscout ack does.
type Snooze struct {
	Types        []alarms.Type `json:"types"`
	Until        int64         `json:"until"`
	Reason       alarms.Reason `json:"reason"`
	OnlyAlerting bool          `json:"only_alerting,omitempty"`
}

// Push is the payload of a push: a notification of utils/alarms, and when its alarm became active, as the pushes
// of one start of an alarm have one collapse ID
type Push struct {
	Type        alarms.Type `json:"type"`
	Kind        alarms.Kind `json:"kind"`
	At          int64       `json:"at"`
	ActiveSince int64       `json:"active_since"`
}

const (
	// clearedExpires is how long a cleared push can be sent, and the others can be sent for their repeat and this
	// (docs/alarms.md)
	clearedExpires = time.Hour
	sendTime       = 2 * time.Minute
	// maxPeriods is how many periods an alarming workflow keeps: the oldest that ended go first, and its records still
	// have them
	maxPeriods = 30
	// maxVars is the longest a period's vars are as JSON, as a device name is the person's
	maxVars = 256
	// renewal is how old a workflow is when a new workflow goes on from it, so a change to the workflow reaches each
	// identity whose alarm stays active
	renewal = 24 * time.Hour
)

// Opens is whether a check of an identity with no open alarming workflow starts one: an alarm on whose rule is true. A
// held check keeps each alarm of the readings as it is, inactive with no alarming workflow, so only the device battery
// can open it.
func Opens(c Check) bool {
	return slices.ContainsFunc(c.Active, func(t alarms.Type) bool {
		return slices.Contains(c.On, t) && (!c.Held || t == alarms.DeviceBattery)
	})
}

// Due is that a check at at, in ms, moves an alarm though it is the last check: an alerting alarm's repeat is due,
// or a snooze ended. The workflow has no timer, so a check that is the same as the last one is given only when Due.
func (a *Alarming) Due(at int64) bool {
	for t, m := range a.Machines.Alarms {
		if m.State.Heard() && at >= m.NotifiedAt+t.RepeatMs() {
			return true
		}
	}
	for _, s := range a.Machines.Snoozes {
		if s.State.StopsAlarm() && at >= s.Until {
			return true
		}
	}
	return false
}

// Machine is the alarming workflow with its tasks. Its waits on time only end it: alarms.Step finds each repeat that
// is due and each snooze that ended from the time of a check, and a check arrives each minute. A timer that moved the
// alarms would move them by the rules of the last check before the check that arrived with it, and push a repeat of an
// alarm that cleared.
func Machine() (*workflow.Machine[Alarming], error) {
	return workflow.Load(yml, workflow.Funcs[Alarming]{
		Tasks: map[string]workflow.Task[Alarming]{"starting": starting, "check": check, "alert": alert, "snooze": snooze,
			"any_alerting": anyAlerting, "any_snoozed": anySnoozed},
		StartWhen: map[string]func(json.RawMessage) bool{"check": func(payload json.RawMessage) bool {
			var c Check
			return json.Unmarshal(payload, &c) == nil && Opens(c)
		}},
	})
}

// starting notes when the workflow started, and is whether it goes on from a workflow before it: a new one has no
// machines, and one that goes on has those of the workflow before it
func starting(a *Alarming, in workflow.Input) (workflow.Result, error) {
	a.Since = in.At
	if len(a.Machines.Alarms) > 0 || len(a.Machines.Snoozes) > 0 {
		return workflow.Result{Outcome: "yes", Reason: "it goes on from a workflow a day old"}, nil
	}
	return workflow.Result{Outcome: "no", Reason: "it is new"}, nil
}

// renew is the outcome renew in place of yes, the wait for the next check, when the workflow is a day old
func (a *Alarming) renew(r workflow.Result, at int64) workflow.Result {
	if r.Outcome == "yes" && at-a.Since >= renewal.Milliseconds() {
		return workflow.Result{Outcome: "renew", Reason: r.Reason + ", and the workflow is a day old"}
	}
	return r
}

// check moves the machines by a check or, after a snooze, by the last check
func check(a *Alarming, in workflow.Input) (workflow.Result, error) {
	if in.Event == "check" {
		var c Check
		if err := json.Unmarshal(in.Payload, &c); err != nil {
			return workflow.Result{}, err
		}
		a.Last = c
	}
	return a.step(in.At)
}

// snooze snoozes the alarms of a snooze, as utils/alarms does. The check after it moves the machines.
func snooze(a *Alarming, in workflow.Input) (workflow.Result, error) {
	var s Snooze
	if err := json.Unmarshal(in.Payload, &s); err != nil {
		return workflow.Result{}, err
	}
	var snoozed []string
	var transitions []Transition
	for _, t := range s.Types {
		if s.OnlyAlerting && !a.Machines.Alarms[t].State.Heard() {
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
		moved := Transition{Type: t, Snooze: true, From: string(tr.From), To: string(tr.To), Reason: tr.Reason, At: tr.At, Until: tr.Until}
		a.Moved, transitions = append(a.Moved, moved), append(transitions, moved)
		snoozed = append(snoozed, fmt.Sprintf("the %s snooze by %s", t, s.Reason))
	}
	if len(snoozed) == 0 {
		return workflow.Result{Outcome: "snoozed", Reason: "it snoozes no alarm"}, nil
	}
	return workflow.Result{Outcome: "snoozed", Reason: strings.Join(snoozed, ", "), Details: transitions}, nil
}

// alert sends the pushes that the step found. Each expires as docs/alarms.md says.
func alert(a *Alarming, _ workflow.Input) (workflow.Result, error) {
	var sends []workflow.Send
	var pushed []string
	for _, push := range a.Pushes {
		expires := time.Duration(push.Type.RepeatMs())*time.Millisecond + sendTime
		if push.Kind == alarms.Cleared {
			expires = clearedExpires
		}
		sends = append(sends, workflow.Send{Effect: "push", Payload: push, Expires: expires})
		pushed = append(pushed, fmt.Sprintf("%s %s", push.Type, push.Kind))
	}
	a.Pushes = nil
	return workflow.Result{Outcome: "pushed", Reason: strings.Join(pushed, ", "), Sends: sends}, nil
}

// step moves the machines at a time by the last check, as utils/alarms does, and keeps the period of each transition.
// It is yes when an alarm started, repeats or cleared, as each needs a push, unless the identity has no phone to push
// to: then the transition keeps that it was not pushed.
func (a *Alarming) step(at int64) (workflow.Result, error) {
	var changes []string
	c := a.Last
	input := alarms.Input{Active: map[alarms.Type]bool{}, Now: at, WakeUrgent: c.WakeUrgent, Silent: c.Silent, Held: c.Held}
	for _, alarm := range alarms.Every(settings.SettingsValues{}) {
		if slices.Contains(c.On, alarm.Type()) {
			input.Alarms = append(input.Alarms, alarm)
		}
	}
	for _, t := range c.Active {
		input.Active[t] = true
	}
	before := a.Machines
	r, err := alarms.Step(a.Machines, input)
	if err != nil {
		return workflow.Result{}, err
	}
	a.Machines = r.Machines
	var transitions []Transition
	for _, tr := range r.SnoozeTransitions {
		a.move(tr.Type, true, string(tr.To), tr.Reason, tr.At, tr.Until, nil)
		transitions = append(transitions, Transition{Type: tr.Type, Snooze: true, From: string(tr.From), To: string(tr.To), Reason: tr.Reason, At: tr.At, Until: tr.Until})
		changes = append(changes, fmt.Sprintf("the %s snooze %s", tr.Type, tr.Reason))
	}
	for _, tr := range r.AlarmTransitions {
		a.move(tr.Type, false, string(tr.To), tr.Reason, tr.At, 0, c.Vars[tr.Type])
		moved := Transition{Type: tr.Type, From: string(tr.From), To: string(tr.To), Reason: tr.Reason, At: tr.At}
		if !tr.From.Active() && tr.Alarm != nil {
			moved.Rule, moved.Vars = cmp.Or(c.Rules[tr.Type], tr.Alarm.Rule().String()), c.Vars[tr.Type]
		}
		if tr.Push != nil && c.NoPhone {
			moved.Push, moved.NoPhone = tr.Push.Kind, true
		} else if tr.Push != nil {
			moved.Push = tr.Push.Kind
			// A cleared alarm is no longer active, so its pushes are of when it was
			since := r.Machines.Alarms[tr.Type].ActiveSince
			if tr.Push.Kind == alarms.Cleared {
				since = before.Alarms[tr.Type].ActiveSince
			}
			a.Pushes = append(a.Pushes, Push{Type: tr.Type, Kind: tr.Push.Kind, At: tr.Push.At, ActiveSince: since})
		}
		transitions = append(transitions, moved)
		change := fmt.Sprintf("%s %s to %s by %s", tr.Type, tr.From, tr.To, tr.Reason)
		if moved.NoPhone {
			change += ", with no phone to push to"
		}
		changes = append(changes, change)
	}
	outcome := "no"
	if len(a.Pushes) > 0 {
		outcome = "yes"
	}
	a.Moved = append(a.Moved, transitions...)
	a.Notify = a.notify(r)
	result := workflow.Result{Outcome: outcome, Reason: strings.Join(changes, ", ")}
	if len(transitions) > 0 {
		result.Details = transitions
	}
	return result, nil
}

// notify is the notify of a step, if an alarm or a snooze moved, the step notified, or the alarms alerting changed.
// It tells of each alarm that moved since the last notify, as it is now.
func (a *Alarming) notify(r alarms.Result) *Notify {
	n := Notify{Notifications: r.Notifications, Alerting: r.Alerting, WasAlerting: a.Alerting}
	var types []alarms.Type
	for _, tr := range a.Moved {
		if !slices.Contains(types, tr.Type) {
			types = append(types, tr.Type)
		}
	}
	for _, t := range alarms.Types {
		if !slices.Contains(types, t) {
			continue
		}
		from := alarms.Inactive
		if i := slices.IndexFunc(a.Moved, func(tr Transition) bool { return tr.Type == t && !tr.Snooze }); i >= 0 {
			from = alarms.State(a.Moved[i].From)
		} else if m, ok := a.Machines.Alarms[t]; ok {
			from = m.State
		}
		alarm := NotifyAlarm{Type: t, From: from, State: alarms.Inactive}
		if m, ok := a.Machines.Alarms[t]; ok {
			alarm.State = m.State
		}
		if s := a.Machines.Snoozes[t]; s.State.StopsAlarm() {
			alarm.SnoozedUntil = new(s.Until)
		}
		n.Alarms = append(n.Alarms, alarm)
	}
	a.Moved, a.Alerting = nil, r.Alerting
	if len(n.Alarms) == 0 && len(n.Notifications) == 0 && slices.Equal(n.Alerting, n.WasAlerting) {
		return nil
	}
	return &n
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

// anyAlerting is whether an alarm alerts
func anyAlerting(a *Alarming, in workflow.Input) (workflow.Result, error) {
	for _, t := range slices.Sorted(maps.Keys(a.Machines.Alarms)) {
		if a.Machines.Alarms[t].State.Heard() {
			return a.renew(workflow.Result{Outcome: "yes", Reason: fmt.Sprintf("%s alerts", t)}, in.At), nil
		}
	}
	return workflow.Result{Outcome: "no"}, nil
}

// anySnoozed is whether an alarm is snoozed. No alarm alerts, so an active alarm is snoozed, or quiet as a louder alarm
// is snoozed: thus no alarm is active when none is snoozed, and the workflow ends. A new alarming
// workflow starts as the machines' zero state: an alarm that starts from inactive always pushes, so it needs no time
// from the one before.
func anySnoozed(a *Alarming, in workflow.Input) (workflow.Result, error) {
	for _, t := range slices.Sorted(maps.Keys(a.Machines.Snoozes)) {
		if a.Machines.Snoozes[t].State.StopsAlarm() {
			until := time.UnixMilli(a.Machines.Snoozes[t].Until).UTC().Format(time.DateTime)
			return a.renew(workflow.Result{Outcome: "yes", Reason: fmt.Sprintf("%s is snoozed until %s", t, until)}, in.At), nil
		}
	}
	return workflow.Result{Outcome: "no"}, nil
}
