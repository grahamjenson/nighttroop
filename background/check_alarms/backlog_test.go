package check_alarms

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/events"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/settings"
)

// late adds a reading of some minutes before the rig's time and publishes it, as an uploader that was offline sends
// its backlog
func (r *rig) late(mgdl, minutesAgo float64) {
	at := r.now.Add(-time.Duration(minutesAgo * float64(time.Minute))).UnixMilli()
	row, err := r.db.CreateGlucoseReading(context.Background(), sitedb.CreateGlucoseReadingParams{
		ID: fmt.Sprint(at), Mgdl: mgdl, ReadingType: "sgv", OccurredAt: at, CreatedByIdentityName: "test",
	})
	require.NoError(r.t, err)
	r.checker.events.Publish(r.site, events.ModelChange(r.site, events.Created, row))
}

// titles are the titles of the pushes Apple was sent, in their order
func (f *fakeApple) titles() []string {
	titles := []string{}
	for _, push := range f.sent() {
		titles = append(titles, push.Title)
	}
	return titles
}

// An uploader that was offline sends its backlog as one request for each reading, the oldest first, and each is
// checked at once, before the next is written. A check of a reading that is old starts and clears no alarm: only the
// readings as they are once one of now is written do. So a low that is over pushes nothing, however many times the
// backlog went under the urgent low, and a low of now pushes "started" one time, at the check of its reading.
func TestABacklogOfOldReadingsStartsNoAlarm(t *testing.T) {
	tests := []struct {
		name string
		// backlog is each reading, the oldest first, as its mg/dL and how many minutes old it is
		backlog [][2]float64
		want    []string
	}{
		{"a low 20 minutes ago, in range now", [][2]float64{{100, 30}, {60, 25}, {45, 20}, {50, 15}, {70, 10}, {95, 5}, {110, 0}}, []string{}},
		{"a low 20 minutes ago, low now", [][2]float64{{100, 30}, {60, 25}, {45, 20}, {50, 15}, {70, 10}, {95, 5}, {40, 2}}, []string{"Urgent low"}},
		{"low the whole time", [][2]float64{{45, 30}, {44, 25}, {43, 20}, {42, 15}, {41, 2}}, []string{"Urgent low"}},
		{"under the urgent low three times, in range now", [][2]float64{{45, 60}, {100, 55}, {45, 50}, {100, 45}, {45, 40}, {100, 35}, {100, 13}, {110, 1}}, []string{}},
		{"under the urgent low three times, low now", [][2]float64{{45, 60}, {100, 55}, {45, 50}, {100, 45}, {45, 40}, {100, 35}, {100, 13}, {45, 1}}, []string{"Urgent low"}},
		{"a low 3 hours ago, and readings of each 5 minutes since", func() [][2]float64 {
			backlog := [][2]float64{{45, 180}}
			for ago := 175.0; ago >= 0; ago -= 5 {
				backlog = append(backlog, [2]float64{100, ago})
			}
			return backlog
		}(), []string{}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			apple := newFakeApple(t)
			r, identity, _ := pushRig(t)
			r.credential()
			for i, reading := range test.backlog {
				r.late(reading[0], reading[1])
				r.check(false)
				if i < len(test.backlog)-1 {
					require.Empty(t, apple.titles(), "after the reading of %v minutes ago", reading[1])
					require.Empty(t, r.transitions(identity), "after the reading of %v minutes ago", reading[1])
				}
			}
			require.Equal(t, test.want, apple.titles())
			require.Len(t, r.transitions(identity), len(test.want))
			// Nothing more comes of the backlog once its readings stopped arriving
			r.now = r.now.Add(settle)
			r.check(false)
			r.check(true)
			require.Equal(t, test.want, apple.titles())
		})
	}
}

// The alarms of a trend are asked at the newest reading, so they are true of an old one: a fast drop at the start of
// a backlog starts no alarm, as glucose is level now
func TestABacklogWithAnOldFastDropStartsNoAlarm(t *testing.T) {
	apple := newFakeApple(t)
	r, identity, _ := pushRig(t)
	r.credential()
	r.alarmsOn(identity, settings.Settings{Alarms: settings.Alarms{FastDrop: settings.ChangeAlarm{Enabled: new(true)}, FastRise: settings.ChangeAlarm{Enabled: new(true)},
		LowPrediction: settings.TimedAlarm{Enabled: new(true)}, Low: settings.TimedAlarm{Enabled: new(true)}, NoData: settings.TimedAlarm{Enabled: new(true)}}})
	for _, reading := range [][2]float64{{200, 40}, {150, 35}, {100, 30}, {100, 25}, {100, 20}, {100, 15}, {100, 10}, {100, 5}, {100, 0}} {
		r.late(reading[0], reading[1])
		r.check(false)
		require.Empty(t, apple.titles(), "after the reading of %v minutes ago", reading[1])
	}
	require.Empty(t, r.transitions(identity))
}

// An uploader that sends an old urgent low and has no newer reading: the child can still be low, so the alarm starts,
// but not at the check of the reading, which can be the first of a backlog. The site stays marked, so the checks of
// each 5 seconds check it again, and the alarm starts once no reading arrived for settle.
func TestAnOldUrgentLowWithNothingNewerStartsOnceItsReadingsStopArriving(t *testing.T) {
	apple := newFakeApple(t)
	r, identity, _ := pushRig(t)
	r.credential()
	r.late(100, 30)
	r.late(45, 20)
	r.check(false)
	require.Empty(t, apple.titles())

	r.now = r.now.Add(settle - time.Second)
	r.check(true)
	r.check(false)
	require.Empty(t, apple.titles())
	require.Empty(t, r.transitions(identity))

	// No event marked the site since the reading: the check that held it did
	r.now = r.now.Add(time.Second)
	checked := r.check(false)
	require.Equal(t, notified(alarms.Started, alarms.UrgentLow, r.now), checked[identity].Notifications)
	require.Equal(t, []string{"Urgent low"}, apple.titles())
	// The push says how old the reading is, as it is too old to be glucose now
	require.Equal(t, "Glucose 2.5 mmol/L, 20 minutes ago. The alarm started on "+r.site+".", apple.sent()[0].Body)

	// It then repeats and clears as an alarm that started on a reading of now
	r.now = r.now.Add(5 * time.Minute)
	r.check(true)
	require.Equal(t, []string{"Urgent low", "Urgent low"}, apple.titles())
	r.reading(100)
	r.check(false)
	require.Equal(t, []string{"Urgent low", "Urgent low", "Urgent low cleared"}, apple.titles())
}

// An urgent low that started on a reading of now keeps repeating when the readings stop, as the uploader of a child
// who is low can stop: it does not go quiet. A backlog that then arrives does not clear it at an old reading over the
// urgent low, and it stays active at the low reading of now, with no "cleared" and no new start.
// A repeat says how old the reading is.
func TestAnAlarmThatStartedKeepsRepeatingWhenReadingsStopAndThroughABacklog(t *testing.T) {
	apple := newFakeApple(t)
	r, identity, _ := pushRig(t)
	r.credential()
	r.reading(45)
	r.check(false)
	want := []string{"Urgent low"}
	for range 6 {
		for range 5 {
			r.now = r.now.Add(time.Minute)
			r.check(true)
		}
		want = append(want, "Urgent low")
		require.Equal(t, want, apple.titles(), "at %s", r.now)
	}
	// Each repeat says the reading, and how old it is once it is too old to be glucose now
	require.Equal(t, "Glucose 2.5 mmol/L. The alarm is still active on "+r.site+".", apple.sent()[2].Body)
	require.Equal(t, "Glucose 2.5 mmol/L, 15 minutes ago. The alarm is still active on "+r.site+".", apple.sent()[3].Body)
	require.Equal(t, "Glucose 2.5 mmol/L, 30 minutes ago. The alarm is still active on "+r.site+".", apple.sent()[6].Body)
	require.Equal(t, []string{fmt.Sprint(identity, " urgent_low alerting")}, r.machines())

	// 32 minutes after the reading its uploader is back: glucose was over the urgent low, and is under it now
	r.now = r.now.Add(2 * time.Minute)
	for _, reading := range [][2]float64{{80, 27}, {90, 22}, {70, 17}} {
		r.late(reading[0], reading[1])
		r.check(false)
		require.Equal(t, want, apple.titles(), "after the reading of %v minutes ago", reading[1])
	}
	r.late(48, 1)
	r.check(false)
	require.Equal(t, want, apple.titles())
	require.Equal(t, []string{fmt.Sprint(identity, " urgent_low alerting")}, r.machines())
	// Its next repeat is 5 minutes after its last
	r.now = r.now.Add(3 * time.Minute)
	r.check(true)
	require.Equal(t, append(want, "Urgent low"), apple.titles())

	// A reading from before the 4 hours that a check reads is only known to be older than them
	r.now = r.now.Add(5 * time.Hour)
	r.check(true)
	sent := apple.sent()
	require.Equal(t, "Glucose 2.7 mmol/L, more than 240 minutes ago. The alarm is still active on "+r.site+".", sent[len(sent)-1].Body)
}

// Readings that always arrive old, as from an uploader whose clock is 15 minutes behind, are not a backlog: the
// alarm starts, at the latest settle after a reading that no other follows that soon, and, for readings that never
// stop arriving that soon, once they were held for maxHold
func TestReadingsThatAlwaysArriveOldStillStartTheAlarm(t *testing.T) {
	t.Run("a reading each minute", func(t *testing.T) {
		apple := newFakeApple(t)
		r, _, _ := pushRig(t)
		r.credential()
		r.late(100, 16)
		r.check(false)
		r.now = r.now.Add(time.Minute)
		r.late(45, 15)
		r.check(false)
		require.Empty(t, apple.titles())
		r.now = r.now.Add(settle)
		r.check(false)
		require.Equal(t, []string{"Urgent low"}, apple.titles())
	})
	t.Run("a reading each 10 seconds", func(t *testing.T) {
		apple := newFakeApple(t)
		r, _, _ := pushRig(t)
		r.credential()
		started := r.now
		for len(apple.titles()) == 0 && r.now.Sub(started) < 2*maxHold {
			r.late(45, 15)
			r.check(false)
			if r.now.Sub(started) < maxHold {
				require.Empty(t, apple.titles(), "after %s", r.now.Sub(started))
			}
			r.now = r.now.Add(10 * time.Second)
		}
		require.Equal(t, []string{"Urgent low"}, apple.titles())
		require.Equal(t, maxHold+10*time.Second, r.now.Sub(started))
	})
}
