// Package syncing is the workflow of the syncs of a site's connector (sync.yaml), of its site with the connector's
// type as its subject. It decides when each sync is, how long a failed sync waits, and when a connector turns off.
// z_workflows.md has its diagram, events and states.
//
// A person's save of the connector gives it the saved event, and starts one if it has none
// (db.ControlDB.ConnectorSaved). The sync effect is in background/connectors. Its payload (Ask) has the wait and
// whether a failure turns the connector off, so the connector's row shows what the workflow decided. The runner sends
// at most BACKGROUND_CONNECTOR_WORKERS syncs at one time, so slow syncs do not delay other workflows' effects. As the
// server starts, each connector that is on and has no open workflow gets one (db.ControlDB.StartConnectorSyncs).
package syncing

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"time"

	"nighttroop.t1d.nz/utils/workflow"
)

//go:embed sync.yaml
var yml []byte

// The waits between syncs, in seconds
const (
	// Interval is the wait after a sync that worked
	Interval int64 = 60
	// MaxBackoff is the longest wait after failed syncs, each of which doubles the wait
	MaxBackoff int64 = 600
)

// The waits after a sync that was skipped, by why. A site not seen in a day is not synced, and is asked again less
// often, as it can be away for weeks. A sync over its limit is tried again soon.
const (
	unseenWait  = 5 * time.Minute
	limitedWait = 10 * time.Second
	skippedWait = 10 * time.Minute
)

// Why a sync was skipped (Result.Why)
const (
	Unseen  = "unseen"  // its site was not seen in the last day
	Limited = "limited" // it is over its rate limit
	Refused = "refused" // its site refuses writes, as it is over its storage
)

// Sync is the context of a connector's syncs
type Sync struct {
	// Synced is whether a sync worked since the person saved the connector's details. Until one does, a failed sync
	// turns the connector off.
	Synced bool `json:"synced"`
	// Interval is the seconds the last sync waited for the next, doubled by each failure in a row. 0 is Interval.
	Interval int64 `json:"interval,omitempty"`
	// LastAt is when, in ms, the last sync ended
	LastAt int64 `json:"last_at,omitempty"`
	// NextAt is when, in ms, the next sync is due
	NextAt int64 `json:"next_at,omitempty"`
	// Syncs is how many syncs it asked for, and so the number of the last
	Syncs int64 `json:"syncs"`
}

// interval is the wait of the last sync, in seconds
func (c *Sync) interval() int64 {
	if c.Interval == 0 {
		return Interval
	}
	return c.Interval
}

// backoff is the wait after the next failed sync, in seconds: twice the last, to at most MaxBackoff
func (c *Sync) backoff() int64 { return min(c.interval()*2, MaxBackoff) }

// Saved is the payload of the saved event
type Saved struct {
	Enabled bool `json:"enabled"`
	// Synced is whether a sync worked with these details. A save of new details is never.
	Synced bool `json:"synced,omitempty"`
}

// Ask is the payload of the sync effect: what the connector's row keeps after the sync, as this workflow decides it
type Ask struct {
	// Sync is the sync's number, which its result gives back
	Sync int64 `json:"sync"`
	// Timed is a sync as a Nightscout entry is due, on top of the usual ones
	Timed bool `json:"timed,omitempty"`
	// Interval is the seconds to the next sync if it works, and Backoff if it fails
	Interval int64 `json:"interval"`
	Backoff  int64 `json:"backoff"`
	// TurnOff is whether a failure turns the connector off, as no sync worked since it was saved
	TurnOff bool `json:"turn_off,omitempty"`
}

// Result is the payload of the synced event: how the sync went
type Result struct {
	Sync int64 `json:"sync"`
	// Outcome is worked, failed, skipped (with Why), off (its row is turned off) or gone (it or its site is gone)
	Outcome string `json:"outcome"`
	Why     string `json:"why,omitempty"`
}

// The outcomes of a sync (Result.Outcome)
const (
	Worked  = "worked"
	Failed  = "failed"
	Skipped = "skipped"
	Off     = "off"
	Gone    = "gone"
)

// Machine is the connector sync workflow with its tasks and timer
func Machine() (*workflow.Machine[Sync], error) {
	return workflow.Load(yml, workflow.Funcs[Sync]{
		Tasks:  map[string]workflow.Task[Sync]{"saved": saved, "sync": sync, "schedule": schedule},
		Timers: map[string]workflow.Timer[Sync]{"next_sync": func(c *Sync, _ workflow.Input) int64 { return c.NextAt }},
	})
}

// saved forgets whether a sync worked, as the details can be new. A connector whose last sync failed waits out its
// backoff, so turning a failed connector off and on does not sync it at once.
func saved(c *Sync, in workflow.Input) (workflow.Result, error) {
	var s Saved
	if err := json.Unmarshal(in.Payload, &s); err != nil {
		return workflow.Result{}, err
	}
	c.Synced = s.Synced
	switch {
	case !s.Enabled:
		return workflow.Result{Outcome: "never", Reason: "it is turned off"}, nil
	case c.interval() > Interval && c.LastAt+c.interval()*1000 > in.At:
		c.NextAt = c.LastAt + c.interval()*1000
		return workflow.Result{Outcome: "later", Reason: fmt.Sprintf("its last sync failed, so it waits %ds from it", c.interval())}, nil
	}
	return workflow.Result{Outcome: "now", Reason: "it is turned on"}, nil
}

// sync asks for the next sync, with what its row keeps after it
func sync(c *Sync, in workflow.Input) (workflow.Result, error) {
	c.Syncs++
	ask := Ask{Sync: c.Syncs, Timed: in.Event == "entry_due", Interval: Interval, Backoff: c.backoff(), TurnOff: !c.Synced}
	return workflow.Result{Outcome: "asked", Sends: []workflow.Send{{Effect: "sync", Payload: ask}}}, nil
}

// schedule sets the time of the next sync by how the last one went, as its Ask said
func schedule(c *Sync, in workflow.Input) (workflow.Result, error) {
	r := Result{Sync: c.Syncs, Outcome: Failed}
	if in.Event == "sync_failed" {
		var failed struct{ Error string }
		if err := json.Unmarshal(in.Payload, &failed); err != nil {
			return workflow.Result{}, err
		}
		r.Why = failed.Error
	} else if err := json.Unmarshal(in.Payload, &r); err != nil {
		return workflow.Result{}, err
	}
	if r.Sync != c.Syncs {
		return workflow.Result{Outcome: "earlier", Reason: fmt.Sprintf("sync %d ended, and sync %d runs", r.Sync, c.Syncs)}, nil
	}
	c.LastAt = in.At
	switch r.Outcome {
	case Worked:
		c.Synced, c.Interval = true, Interval
		c.NextAt = in.At + Interval*1000
		return workflow.Result{Outcome: "worked", Reason: fmt.Sprintf("it syncs again in %ds", Interval)}, nil
	case Skipped:
		wait := skippedWait
		switch r.Why {
		case Unseen:
			wait = unseenWait
		case Limited:
			wait = limitedWait
		}
		c.NextAt = in.At + wait.Milliseconds()
		return workflow.Result{Outcome: "skipped", Reason: fmt.Sprintf("it was skipped (%s), so it syncs again in %s", r.Why, wait)}, nil
	case Off:
		return workflow.Result{Outcome: "off", Reason: "its connector is turned off"}, nil
	case Gone:
		return workflow.Result{Outcome: "gone", Reason: "its connector or its site is gone"}, nil
	}
	c.Interval = c.backoff()
	c.NextAt = in.At + c.Interval*1000
	if !c.Synced {
		return workflow.Result{Outcome: "off", Reason: "its first sync failed: " + r.Why}, nil
	}
	return workflow.Result{Outcome: "failed", Reason: fmt.Sprintf("it failed, so it syncs again in %ds: %s", c.Interval, r.Why)}, nil
}
