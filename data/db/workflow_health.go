package db

import (
	"context"
	"log/slog"
	"time"

	"nighttroop.t1d.nz/data/sql/workflowdb"
)

// What the runner did not do in its time, for the readiness check (publicapi.Ready): a run that is late, workflows
// that stay due, and effects that stay not sent. Each run counts them as it ends, so the check reads only memory.
const (
	// WorkflowLate is how long after its time a workflow that is still due is late, and how long with no run is late:
	// far more than the 5 seconds between runs and the 30 seconds a run waits for its sends
	WorkflowLate = 5 * time.Minute
	// EffectLate is how long an effect can be not sent, and not given up, before it is late: more than the 35 minutes
	// one send of the site workflow has, and than the 5 tries of 37 minutes that an effect has if its YAML gives none
	EffectLate = time.Hour
	// EffectFailedFor is how long an effect that was given up or that expired is counted as failed
	EffectFailedFor = 24 * time.Hour
	// maxLateCount is the most that each count is, so a run reads no more rows than this of each index
	maxLateCount = 1000
)

// WorkflowHealth is what the runner did not do in its time, as its last run that ended counted it
type WorkflowHealth struct {
	// RanAt is when the last run ended, in ms by the runner's clock, or when the runner was made if none has. A run
	// ends though workflows failed in it, and does not end if the DB refused a read.
	RanAt int64
	// Workflows are the open workflows due for more than WorkflowLate, Effects the effects not sent and not given up
	// for more than EffectLate, and Failed the effects given up or expired, of the last EffectFailedFor. Each is at
	// most 1000.
	Workflows, Effects, Failed int64
}

// Status is late if no run ended for WorkflowLate, stuck if a workflow or an effect is late, and else ok. An effect
// that failed is not stuck: its workflow was told.
func (h WorkflowHealth) Status(now int64) string {
	switch {
	case now-h.RanAt > WorkflowLate.Milliseconds():
		return "late"
	case h.Workflows+h.Effects > 0:
		return "stuck"
	}
	return "ok"
}

// Health is what the last run that ended counted
func (r *WorkflowRunner) Health() WorkflowHealth { return *r.health.Load() }

// ran ends a run at now: it counts what is late, and logs an error when that starts, not at each run
func (r *WorkflowRunner) ran(ctx context.Context, now int64) error {
	row, err := r.db.Queries.CountLateWorkflows(ctx, workflowdb.CountLateWorkflowsParams{Now: now, Limit: maxLateCount,
		WorkflowsBefore: now - WorkflowLate.Milliseconds(), EffectsBefore: now - EffectLate.Milliseconds(),
		FailedAfter: now - EffectFailedFor.Milliseconds()})
	if err != nil {
		return err
	}
	h := WorkflowHealth{RanAt: now, Workflows: row.Workflows, Effects: row.Effects, Failed: row.Failed}
	if was := r.health.Swap(&h); was.Workflows+was.Effects == 0 && h.Workflows+h.Effects > 0 {
		slog.ErrorContext(ctx, "Workflows are stuck: /ready has their counts", "workflows", h.Workflows, "effects", h.Effects)
	}
	return nil
}
