// Package backfilling is the workflow of one backfill of a site's connector (backfill.yaml). Its open workflow is the
// lock that lets a connector have one backfill at a time, so a request while one is open gets 409. The effect that
// fetches the records is in background/connectors: it keeps how the backfill went on the connector's row, and the
// workflow ends when it ends. z_workflows.md has its diagram, events and states.
package backfilling

import (
	_ "embed"
	"time"

	"nighttroop.t1d.nz/utils/workflow"
)

//go:embed backfill.yaml
var yml []byte

// Range is the context of a backfill: when, in ms, it fetches records from and up to, and the recent days it fetches
// again, when they are not in that range already
type Range struct {
	From       int64
	To         int64
	RecentFrom int64 `json:",omitempty"`
	RecentTo   int64 `json:",omitempty"`
}

// Ranges are the backfill's times, from and to, and its recent days when it has them
func (r Range) Ranges() [][2]time.Time {
	ranges := [][2]time.Time{{time.UnixMilli(r.From), time.UnixMilli(r.To)}}
	if r.RecentTo > 0 {
		ranges = append(ranges, [2]time.Time{time.UnixMilli(r.RecentFrom), time.UnixMilli(r.RecentTo)})
	}
	return ranges
}

// Machine is the backfill workflow with its task
func Machine() (*workflow.Machine[Range], error) {
	return workflow.Load(yml, workflow.Funcs[Range]{Tasks: map[string]workflow.Task[Range]{"backfill": backfill}})
}

// backfill sends the backfill of its range
func backfill(r *Range, _ workflow.Input) (workflow.Result, error) {
	return workflow.Result{Outcome: "asked", Sends: []workflow.Send{{Effect: "backfill", Payload: r}}}, nil
}
