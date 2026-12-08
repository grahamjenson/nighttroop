package alarms

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

// TestInvariants runs thousands of random steps, with every alarm turned on, and checks what must always hold after
// each:
//
//   - an alarm is active exactly when oracle, a slower and simpler reading of its condition, says it is
//   - an alarm is alerting exactly when it is active, not snoozed, and its louder alarm is not active
//   - an alerting alarm not notified within its repeat notifies, and only alerting alarms start or repeat
//   - each alarm's notifications go started, then repeated, then cleared, and none is left started once inactive
//   - the last notification of an alerting alarm is that it started or repeated, never that it cleared, or none
//   - an alarm never repeats sooner than its repeat, but as the louder alarm that quieted it stops
//
// A failure prints the timeline that made it, which can be pasted into a test in alarms_test.go to debug it.
func TestInvariants(t *testing.T) {
	const configText = "urgent_low 56, low 72 5m, predicted_low 72 20m, urgent_high 270, high 180 30m, fast_rise 18 15m, fast_drop 18 15m, no_data 20m"
	config := parseConfig(t, configText)
	turnedOn := map[Type]Alarm{}
	for _, alarm := range config {
		turnedOn[alarm.Type()] = alarm
	}
	// quietedBy is which alarms quiet which, written out again here as what the alarms must do
	quietedBy := map[Type]Type{Low: UrgentLow, PredictedLow: Low, High: UrgentHigh}

	for seed := range uint64(200) {
		r := rand.New(rand.NewPCG(seed, 1))
		state := Machines{}
		var readings []Reading
		var lines []string
		readingAt := map[int64]bool{}
		started := map[Type]bool{}
		notifiedAt := map[Type]int64{}
		snoozedUntil := map[Type]int64{}
		now, mgdl := start, float64(40+r.IntN(260))

		for range 200 {
			// Mostly every few minutes, sometimes a gap long enough for no data
			now += int64(1+r.IntN(10)) * minute / 2
			if r.IntN(30) == 0 {
				now += 25 * minute
			}
			line := since(now) + " "
			switch n := r.IntN(20); {
			case n < 12:
				mgdl = max(39, min(400, mgdl+float64(r.IntN(41)-20)))
				if readingAt[now] {
					line += "check"
					break
				}
				readingAt[now] = true
				readings = append(readings, Reading{At: now, Mgdl: mgdl})
				line += fmt.Sprint(mgdl)
			case n < 14:
				// A backfilled reading for an earlier time, as a sync catching up sends
				at := max(start, now-int64(1+r.IntN(30))*minute)
				if readingAt[at] {
					line += "check"
					break
				}
				readingAt[at] = true
				value := float64(40 + r.IntN(260))
				readings = append(readings, Reading{At: at, Mgdl: value})
				line += fmt.Sprintf("%v at %s", value, since(at))
			case n < 15:
				alarm := Types[r.IntN(len(Types))]
				until := now + int64(r.IntN(60))*minute
				state = snooze(t, state, alarm, now, until)
				snoozedUntil[alarm] = until
				line += fmt.Sprintf("snooze %s %s", alarm, since(until-now+start))
			default:
				line += "check"
			}
			lines = append(lines, line)

			result, err := check(config, state, seriesOf(now, readings), now)
			if err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
			wasQuiet := map[Type]bool{}
			for _, alarm := range Types {
				wasQuiet[alarm] = state.Alarms[alarm].State == Quiet
			}
			state = result.Machines
			fail := func(format string, args ...any) {
				t.Helper()
				t.Fatalf("seed %d: %s\n\nstate: %s\n\n{\n\tname:   \"seed %d\",\n\tconfig: %q,\n\ttimeline: `\n\t\t%s\n\t`,\n},",
					seed, fmt.Sprintf(format, args...), formatState(state), seed, configText, strings.Join(lines, "\n\t\t"))
			}

			active, alerting := map[Type]bool{}, map[Type]bool{}
			for _, alarm := range result.Active {
				active[alarm] = true
			}
			for _, alarm := range result.Alerting {
				alerting[alarm] = true
			}
			for _, alarm := range Types {
				if want := oracle(turnedOn[alarm], readings, now); active[alarm] != want {
					fail("%s is active %v, but the oracle says %v", alarm, active[alarm], want)
				}
				if got := state.Alarms[alarm].ActiveSince != 0; got != active[alarm] {
					fail("%s's state is active %v, but the result says %v", alarm, got, active[alarm])
				}
				if want := active[alarm] && now >= snoozedUntil[alarm] && !active[quietedBy[alarm]]; alerting[alarm] != want {
					fail("%s is alerting %v, want %v", alarm, alerting[alarm], want)
				}
			}

			notified, sounded := map[Type]bool{}, map[Type]bool{}
			for _, notification := range result.Notifications {
				alarm := notification.Type
				if notified[alarm] {
					fail("%s notified twice in one check", alarm)
				}
				notified[alarm] = true
				switch notification.Kind {
				case Started:
					if started[alarm] {
						fail("%s started again without clearing", alarm)
					}
					started[alarm] = true
				case Repeated, Cleared:
					if !started[alarm] {
						fail("%s %s without starting", alarm, notification.Kind)
					}
					started[alarm] = notification.Kind == Repeated
				}
				if notification.Kind == Cleared {
					continue
				}
				sounded[alarm] = true
				if !alerting[alarm] {
					fail("%s %s while not alerting", alarm, notification.Kind)
				}
				if notification.Kind == Repeated && !wasQuiet[alarm] && now-notifiedAt[alarm] < turnedOn[alarm].RepeatMs() {
					fail("%s repeated %s after it last notified", alarm, since(now-notifiedAt[alarm]+start))
				}
			}

			for _, alarm := range Types {
				due := alerting[alarm] && (notifiedAt[alarm] == 0 || wasQuiet[alarm] || now-notifiedAt[alarm] >= turnedOn[alarm].RepeatMs())
				if due && !sounded[alarm] {
					fail("%s is alerting and due, but did not notify", alarm)
				}
				if alerting[alarm] && !started[alarm] {
					fail("%s is alerting, but its last notification is not that it started or repeated", alarm)
				}
				if sounded[alarm] {
					notifiedAt[alarm] = now
				}
				if started[alarm] && !active[alarm] {
					fail("%s is not active, but was not cleared", alarm)
				}
			}
		}
	}
}

// TestStepInvariants steps the machines thousands of times with rules that are true or false at random, alarms turned
// on and off, snoozes, wake when urgent, and rows in a state the code does not know, and checks after each step:
//
//   - the last notification of an alerting alarm is that it started or repeated, never that it cleared, or none
//   - only a machine that goes to alerting starts or repeats, so a snoozed or quiet alarm is silent
//   - an alarm repeats sooner than its repeat only as the louder alarm that quieted it stops
//   - the same step again moves no machine, so a check that runs twice does not notify twice
//   - a held step starts and clears no alarm of the readings, but one turned off
func TestStepInvariants(t *testing.T) {
	every := parseConfig(t, "urgent_low 56, low 72 5m, predicted_low 72 20m, urgent_high 270, high 180 30m, fast_rise 18 15m, fast_drop 18 15m, no_data 20m")
	for seed := range uint64(500) {
		r := rand.New(rand.NewPCG(seed, 2))
		state, now := Machines{}, start
		last, notifiedAt := map[Type]Kind{}, map[Type]int64{}
		var lines []string
		for range 150 {
			now += int64(1+r.IntN(8)) * minute / 2
			line := since(now)
			if r.IntN(6) == 0 {
				alarm, minutes := Types[r.IntN(len(Types))], int64(r.IntN(40))
				state = snooze(t, state, alarm, now, now+minutes*minute)
				line += fmt.Sprintf(" snooze %s %dm", alarm, minutes)
			}
			if alarm := Types[r.IntN(len(Types))]; r.IntN(50) == 0 && state.Alarms != nil {
				machine := state.Alarms[alarm]
				machine.State = "later"
				state.Alarms[alarm] = machine
				line += fmt.Sprintf(" unknown %s", alarm)
			}
			in := Input{Active: map[Type]bool{}, Now: now, WakeUrgent: r.IntN(2) == 0, Held: r.IntN(5) == 0}
			if in.Held {
				line += " held"
			}
			repeat := map[Type]int64{}
			for _, alarm := range every {
				if r.IntN(8) != 0 {
					in.Alarms = append(in.Alarms, alarm)
					repeat[alarm.Type()] = alarm.RepeatMs()
				}
				if in.Active[alarm.Type()] = r.IntN(3) != 0; in.Active[alarm.Type()] && repeat[alarm.Type()] != 0 {
					line += " " + string(alarm.Type())
				}
			}
			lines = append(lines, line)
			fail := func(format string, args ...any) {
				t.Helper()
				t.Fatalf("seed %d: %s\n\nstate: %s\n\n%s", seed, fmt.Sprintf(format, args...), formatState(state), strings.Join(lines, "\n"))
			}
			result, err := Step(state, in)
			if err != nil {
				fail("%v", err)
			}
			state = result.Machines
			for _, tr := range result.AlarmTransitions {
				// A held step starts and clears no alarm of the readings that is on
				if started, cleared := tr.From == Inactive, tr.To == Inactive && tr.Reason != ByOff; in.Held && tr.Type != DeviceBattery && (started || cleared) {
					fail("%s went from %s to %s in a held step", tr.Type, tr.From, tr.To)
				}
				if tr.Push == nil {
					continue
				}
				if tr.Push.Kind != Cleared && tr.To != Alerting {
					fail("%s %s as it went to %s", tr.Type, tr.Push.Kind, tr.To)
				}
				if tr.Push.Kind == Repeated && tr.From != Quiet && now-notifiedAt[tr.Type] < repeat[tr.Type] {
					fail("%s repeated %s after it last notified", tr.Type, since(now-notifiedAt[tr.Type]+start))
				}
				if last[tr.Type] = tr.Push.Kind; tr.Push.Kind != Cleared {
					notifiedAt[tr.Type] = now
				}
			}
			for _, alarm := range result.Alerting {
				if last[alarm] != Started && last[alarm] != Repeated {
					fail("%s is alerting, but its last notification is %q", alarm, last[alarm])
				}
			}
			if again, err := Step(state, in); err != nil || len(again.AlarmTransitions)+len(again.SnoozeTransitions) > 0 {
				fail("the same step again moved a machine: %v %v %v", again.AlarmTransitions, again.SnoozeTransitions, err)
			}
		}
	}
}

// oracle is whether an alarm's condition holds, worked out the slow way: for no data, whether the newest reading is
// at least its minutes old; for the low and the high, whether glucose is beyond the threshold with no reading of
// their minutes that is not; for the urgent ones, whether the newest reading is beyond the threshold
func oracle(alarm Alarm, readings []Reading, now int64) bool {
	if alarm == nil || len(readings) == 0 {
		return false
	}
	newest := readings[0]
	for _, reading := range readings {
		if reading.At > newest.At {
			newest = reading
		}
	}
	var mgdl float64
	var minutes int64
	under := false
	// changed is from the oldest reading within minutes of the newest to the newest, and the minutes between them
	changed := func(minutes int64) (float64, float64) {
		oldest := newest
		for _, reading := range readings {
			if newest.At-reading.At <= minutes*minute && reading.At < oldest.At {
				oldest = reading
			}
		}
		return newest.Mgdl - oldest.Mgdl, float64(newest.At-oldest.At) / float64(minute)
	}
	switch a := alarm.(type) {
	case NoDataAlarm:
		return now-newest.At >= a.Minutes*minute
	case PredictedLowAlarm:
		// Falling over at least 5 of the last 15 minutes, and under the low that many minutes on at that rate
		change, over := changed(15)
		return change < 0 && over >= 5 && newest.Mgdl+change/over*float64(a.Minutes) < a.Mgdl
	case FastRiseAlarm:
		change, _ := changed(a.Minutes)
		return change >= a.Mgdl
	case FastDropAlarm:
		change, _ := changed(a.Minutes)
		return -change >= a.Mgdl
	case UrgentLowAlarm:
		mgdl, under = a.Mgdl, true
	case LowAlarm:
		mgdl, minutes, under = a.Mgdl, a.Minutes, true
	case UrgentHighAlarm:
		mgdl = a.Mgdl
	case HighAlarm:
		mgdl, minutes = a.Mgdl, a.Minutes
	}
	beyond := func(reading Reading) bool {
		if under {
			return reading.Mgdl < mgdl
		}
		return reading.Mgdl > mgdl
	}
	// The low and the high: the newest reading is beyond the threshold and still glucose, 12 minutes or less old,
	// and no reading of the alarm's minutes was not beyond it. They are asked at now, or at the newest reading if a
	// clock that is ahead put it after now.
	switch alarm.(type) {
	case LowAlarm, HighAlarm:
		at := max(now, newest.At)
		if at-newest.At > 12*minute || !beyond(newest) {
			return false
		}
		for _, reading := range readings {
			if !beyond(reading) && reading.At > at-minutes*minute {
				return false
			}
		}
		return true
	}
	for _, from := range readings {
		if newest.At-from.At < minutes*minute {
			continue
		}
		all := true
		for _, reading := range readings {
			if reading.At >= from.At && !beyond(reading) {
				all = false
				break
			}
		}
		if all {
			return true
		}
	}
	return false
}

// since is a time as a duration since the timeline started, as the rig writes it
func since(ms int64) string {
	return (time.Duration(ms-start) * time.Millisecond).String()
}
