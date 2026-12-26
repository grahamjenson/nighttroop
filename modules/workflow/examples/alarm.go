package examples

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/grahamjenson/nighttroop/modules/workflow"
)

// Alarm is the context of an alarm workflow: the level it alarms under, the newest reading, the pushes since it
// started, when its snooze ends, and the periods it was low, which a page of alarms shows with no other table
type Alarm struct {
	Below        float64  `json:"below"`
	Glucose      float64  `json:"glucose"`
	Pushes       int      `json:"pushes"`
	SnoozedUntil int64    `json:"snoozed_until"`
	Periods      []Period `json:"periods"`
}

// Period is a time the alarm was low: when it started, why, and when it ended, if it did
type Period struct {
	StartedAt int64  `json:"started_at"`
	EndedAt   *int64 `json:"ended_at,omitempty"`
	Reason    string `json:"reason"`
}

// escalateAfter is how many pushes with no answer the followers are pushed after, unheardAfter how many it stops
// after, and ackSnooze how long an ack
// snoozes. A push expires when the next would be sent, and a push that the alarm cleared after an hour. maxPeriods is
// how many periods the context keeps: this alarm can stay open for days, but one that ends when its periods end needs no cap.
const (
	escalateAfter = 3
	unheardAfter  = 24
	ackSnooze     = 30 * time.Minute
	pushExpires   = 7 * time.Minute
	clearExpires  = time.Hour
	maxPeriods    = 10
)

// Push is the payload of a push the alarm sends
type Push struct {
	Title   string  `json:"title"`
	Glucose float64 `json:"glucose"`
}

// AlarmFuncs are the Go tasks and timer alarm.yaml names
var AlarmFuncs = workflow.Funcs[Alarm]{
	Tasks: map[string]workflow.Task[Alarm]{
		"check": func(a *Alarm, in workflow.Input) (workflow.Result, error) {
			if err := a.read(in); err != nil {
				return workflow.Result{}, err
			} else if a.Glucose < a.Below {
				reason := fmt.Sprintf("%g mg/dL is under %g", a.Glucose, a.Below)
				a.startPeriod(in.At, reason)
				return workflow.Result{Outcome: "yes", Reason: reason}, nil
			}
			a.endPeriod(in.At)
			return workflow.Result{Outcome: "no", Reason: fmt.Sprintf("%g mg/dL is not under %g", a.Glucose, a.Below)}, nil
		},
		"alert": func(a *Alarm, in workflow.Input) (workflow.Result, error) {
			if a.Pushes >= unheardAfter {
				a.endPeriod(in.At)
				return workflow.Result{Outcome: "unheard", Reason: fmt.Sprintf("%d pushes had no answer", a.Pushes)}, nil
			}
			a.Pushes++
			sends := []workflow.Send{{Effect: "push", Payload: Push{Title: "Low", Glucose: a.Glucose}, Expires: pushExpires}}
			if a.Pushes <= escalateAfter {
				return workflow.Result{Outcome: "no", Reason: fmt.Sprintf("push %d", a.Pushes), Sends: sends}, nil
			}
			sends = append(sends, workflow.Send{Effect: "push_followers", Payload: Push{Title: "Low, with no answer", Glucose: a.Glucose},
				Expires: pushExpires})
			return workflow.Result{Outcome: "yes", Reason: fmt.Sprintf("push %d, and %d had no answer", a.Pushes, escalateAfter), Sends: sends}, nil
		},
		"recheck": func(a *Alarm, in workflow.Input) (workflow.Result, error) {
			if err := a.read(in); err != nil {
				return workflow.Result{}, err
			} else if a.Glucose >= a.Below {
				a.Pushes = 0
				a.endPeriod(in.At)
				return workflow.Result{Outcome: "no", Reason: fmt.Sprintf("%g mg/dL is not under %g", a.Glucose, a.Below),
					Sends: []workflow.Send{{Effect: "push", Payload: Push{Title: "Low cleared", Glucose: a.Glucose}, Expires: clearExpires}}}, nil
			}
			return workflow.Result{Outcome: "yes", Reason: fmt.Sprintf("%g mg/dL is still under %g", a.Glucose, a.Below)}, nil
		},
		"no_answer": func(a *Alarm, in workflow.Input) (workflow.Result, error) {
			if a.Pushes > escalateAfter {
				return workflow.Result{Outcome: "yes", Reason: fmt.Sprintf("%d pushes had no answer", a.Pushes)}, nil
			}
			return workflow.Result{Outcome: "no", Reason: fmt.Sprintf("%d of %d pushes had no answer", a.Pushes, escalateAfter)}, nil
		},
		"snooze": func(a *Alarm, in workflow.Input) (workflow.Result, error) {
			wait := ackSnooze
			if in.Event == "snooze" {
				var snooze struct{ Minutes int }
				if err := json.Unmarshal(in.Payload, &snooze); err != nil || snooze.Minutes < 1 || snooze.Minutes > 24*60 {
					return workflow.Result{}, fmt.Errorf("a snooze is 1 to 1440 minutes")
				}
				wait = time.Duration(snooze.Minutes) * time.Minute
			}
			a.Pushes, a.SnoozedUntil = 0, in.At+wait.Milliseconds()
			return workflow.Result{Outcome: "snoozed", Reason: fmt.Sprintf("the %s snoozes it for %s", in.Event, wait)}, nil
		},
	},
	Timers: map[string]workflow.Timer[Alarm]{
		"snooze_end": func(a *Alarm, _ workflow.Input) int64 { return a.SnoozedUntil },
	},
}

// read keeps the reading of a reading event
func (a *Alarm) read(in workflow.Input) error {
	var reading struct{ Glucose float64 }
	if err := json.Unmarshal(in.Payload, &reading); err != nil || reading.Glucose <= 0 || reading.Glucose > 1000 {
		return fmt.Errorf("a reading is over 0 and at most 1000 mg/dL")
	}
	a.Glucose = reading.Glucose
	return nil
}

// startPeriod starts a period, if none is open, and keeps only the newest periods
func (a *Alarm) startPeriod(at int64, reason string) {
	if n := len(a.Periods); n > 0 && a.Periods[n-1].EndedAt == nil {
		return
	}
	a.Periods = append(a.Periods, Period{StartedAt: at, Reason: reason})
	if len(a.Periods) > maxPeriods {
		a.Periods = a.Periods[len(a.Periods)-maxPeriods:]
	}
}

// endPeriod ends the open period, if there is one
func (a *Alarm) endPeriod(at int64) {
	if n := len(a.Periods); n > 0 && a.Periods[n-1].EndedAt == nil {
		a.Periods[n-1].EndedAt = &at
	}
}
