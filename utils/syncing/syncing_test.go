package syncing_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grahamjenson/nighttroop/modules/workflow"
	"nighttroop.t1d.nz/utils/syncing"
)

// connector steps a connector's workflow, and keeps the Ask of each sync it sends
type connector struct {
	t   *testing.T
	m   *workflow.Machine[syncing.Sync]
	s   workflow.Snapshot[syncing.Sync]
	ask syncing.Ask
}

func newConnector(t *testing.T) *connector {
	m, err := syncing.Machine()
	require.NoError(t, err)
	s, _, err := m.Start(syncing.Sync{}, 0)
	require.NoError(t, err)
	require.Equal(t, "turned_off", s.State, "a new workflow waits for the save")
	return &connector{t: t, m: m, s: s}
}

// step gives the workflow an event at a time (in seconds), or only the time, and is the state it moved to
func (c *connector) step(at int64, event string, payload any) string {
	in := workflow.Input{At: at * 1000, Event: event}
	if payload != nil {
		raw, err := json.Marshal(payload)
		require.NoError(c.t, err)
		in.Payload = raw
	}
	s, rec, err := c.m.Step(c.s, in)
	require.NoError(c.t, err)
	c.s = s
	for _, e := range rec.Effects {
		require.Equal(c.t, "sync", e.Name)
		c.ask = syncing.Ask{}
		require.NoError(c.t, json.Unmarshal(e.Payload, &c.ask))
	}
	return s.State
}

// synced ends the last sync asked for, at a time, with an outcome
func (c *connector) synced(at int64, outcome, why string) string {
	return c.step(at, "synced", syncing.Result{Sync: c.ask.Sync, Outcome: outcome, Why: why})
}

// next is the seconds to the next sync
func (c *connector) next() int64 {
	require.NotNil(c.t, c.s.WakeAt)
	return (*c.s.WakeAt - c.s.EnteredAt) / 1000
}

// A connector syncs each minute while it works. A failed sync doubles the wait, to at most 10 minutes, and one that
// works sets it back to a minute.
func TestAFailedSyncBacksOffAndOneThatWorksDoesNot(t *testing.T) {
	c := newConnector(t)
	require.Equal(t, "syncing", c.step(0, "saved", syncing.Saved{Enabled: true}))
	assert.Equal(t, syncing.Ask{Sync: 1, Interval: 60, Backoff: 120, TurnOff: true}, c.ask, "a failed first sync turns it off")
	require.Equal(t, "waiting", c.synced(1, syncing.Worked, ""))
	assert.Equal(t, int64(60), c.next())
	require.Equal(t, "syncing", c.step(61, "", nil))
	assert.Equal(t, syncing.Ask{Sync: 2, Interval: 60, Backoff: 120}, c.ask, "after one worked, a failure does not turn it off")

	at := int64(62)
	for _, wait := range []int64{120, 240, 480, 600, 600} {
		require.Equal(t, "backing_off", c.synced(at, syncing.Failed, "HTTP 500"))
		assert.Equal(t, wait, c.next())
		assert.Equal(t, "syncing", c.step(at+wait, "", nil))
		at += wait
	}
	require.Equal(t, "waiting", c.synced(at, syncing.Worked, ""))
	assert.Equal(t, int64(60), c.next())
}

// A failed first sync turns the connector off until the person saves it again. Saved again soon, it waits out its
// backoff, then a sync that works keeps it on.
func TestAFailedFirstSyncTurnsTheConnectorOff(t *testing.T) {
	c := newConnector(t)
	c.step(0, "saved", syncing.Saved{Enabled: true})
	require.Equal(t, "turned_off", c.synced(1, syncing.Failed, "bad password"))
	require.Equal(t, "turned_off", c.step(1000, "", nil), "it waits for a save")

	c = newConnector(t)
	c.step(0, "saved", syncing.Saved{Enabled: true})
	c.synced(1, syncing.Failed, "bad password")
	require.Equal(t, "backing_off", c.step(30, "saved", syncing.Saved{Enabled: true}))
	assert.Equal(t, int64(91), c.next(), "120 seconds from the failure")
	require.Equal(t, "syncing", c.step(121, "", nil))
	assert.True(t, c.ask.TurnOff)
	require.Equal(t, "waiting", c.synced(122, syncing.Worked, ""))

	// Saved as off, it syncs no more
	require.Equal(t, "turned_off", c.step(130, "saved", syncing.Saved{Enabled: false}))
}

// A sync that does not end in an hour failed, so the connector backs off, and the end that comes after it is not read
func TestASyncThatDoesNotEndFailed(t *testing.T) {
	c := newConnector(t)
	c.step(0, "saved", syncing.Saved{Enabled: true})
	require.Equal(t, "waiting", c.synced(1, syncing.Worked, ""))
	require.Equal(t, "syncing", c.step(61, "", nil))
	require.Equal(t, "syncing", c.step(61+3599, "", nil))
	require.Equal(t, "backing_off", c.step(61+3600, "", nil))
	assert.Equal(t, int64(120), c.next())
	assert.Equal(t, "backing_off", c.synced(61+3601, syncing.Worked, ""))
}

// A connector saved again while it syncs asks for a sync of its new details, and the end of the sync before is not
// its result
func TestASaveWhileASyncRunsSyncsAgain(t *testing.T) {
	c := newConnector(t)
	c.step(0, "saved", syncing.Saved{Enabled: true})
	first := c.ask
	require.Equal(t, "syncing", c.step(1, "saved", syncing.Saved{Enabled: true}))
	require.Equal(t, first.Sync+1, c.ask.Sync)
	require.Equal(t, "syncing", c.step(2, "synced", syncing.Result{Sync: first.Sync, Outcome: syncing.Failed}))
	require.Equal(t, "waiting", c.synced(3, syncing.Worked, ""))
}

// A Nightscout entry that is due syncs a connector that works, as a timed sync, and not one that is failing
func TestAnEntryDueSyncsOnlyAConnectorThatWorks(t *testing.T) {
	c := newConnector(t)
	c.step(0, "saved", syncing.Saved{Enabled: true})
	c.synced(1, syncing.Worked, "")
	require.Equal(t, "syncing", c.step(20, "entry_due", nil))
	assert.True(t, c.ask.Timed)
	require.Equal(t, "backing_off", c.synced(21, syncing.Failed, "timeout"))
	require.Equal(t, "backing_off", c.step(30, "entry_due", nil))
}

// A skipped sync waits by why, the server's failure to sync is a failed sync, a connector whose row is off turns off,
// and one that is gone ends
func TestOtherOutcomes(t *testing.T) {
	for why, wait := range map[string]int64{syncing.Unseen: 300, syncing.Limited: 10, syncing.Refused: 600} {
		c := newConnector(t)
		c.step(0, "saved", syncing.Saved{Enabled: true, Synced: true})
		require.Equal(t, "waiting", c.synced(1, syncing.Skipped, why))
		assert.Equal(t, wait, c.next(), why)
	}

	c := newConnector(t)
	c.step(0, "saved", syncing.Saved{Enabled: true, Synced: true})
	require.Equal(t, "backing_off", c.step(1, "sync_failed", map[string]string{"error": "the sender panicked"}))
	c.step(200, "", nil)
	require.Equal(t, "turned_off", c.synced(201, syncing.Off, ""))
	require.Equal(t, "syncing", c.step(400, "saved", syncing.Saved{Enabled: true}))
	require.Equal(t, "removed", c.synced(401, syncing.Gone, ""))
	assert.True(t, c.m.Definition.States[c.s.State].End)

	c = newConnector(t)
	c.step(0, "saved", syncing.Saved{Enabled: true})
	require.Equal(t, "removed", c.step(1, "removed", nil))
}

const day = int64(24 * 60 * 60)

// A workflow a day old is renewed after its next sync, in the wait the sync moved it to: the workflow that goes on
// from it starts in that wait, with its context, and is renewed a day after it started
func TestRenewedADayOld(t *testing.T) {
	c := newConnector(t)
	assert.Equal(t, "syncing", c.step(0, "saved", syncing.Saved{Enabled: true}))
	assert.Equal(t, "waiting", c.synced(1, syncing.Worked, ""), "a workflow less than a day old is not renewed")
	assert.Equal(t, "syncing", c.step(day, "", nil))
	assert.Equal(t, "renewed", c.synced(day+1, syncing.Failed, "down"))

	// The next workflow starts from the context, in the wait the last sync moved it to, and syncs when it is due
	s, _, err := c.m.Start(c.s.Context, (day+1)*1000)
	require.NoError(t, err)
	assert.Equal(t, "backing_off", s.State)
	assert.Equal(t, c.s.Context.Syncs, s.Context.Syncs)
	assert.Equal(t, c.s.Context.NextAt, *s.WakeAt)
	c.s = s
	assert.Equal(t, "syncing", c.step(day+200, "", nil))
	assert.Equal(t, "waiting", c.synced(day+201, syncing.Worked, ""), "it is not a day old")
}

// A connector turned off waits for its save, and is renewed after a day, still turned off
func TestRenewedTurnedOff(t *testing.T) {
	c := newConnector(t)
	assert.Equal(t, "renewed", c.step(day, "", nil))
	s, _, err := c.m.Start(c.s.Context, day*1000)
	require.NoError(t, err)
	assert.Equal(t, "turned_off", s.State)
}
