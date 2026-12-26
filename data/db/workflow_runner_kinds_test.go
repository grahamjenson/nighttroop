package db_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grahamjenson/nighttroop/modules/workflow"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/testutils"
)

// A setting of a kind that the runner refused to add, as a deferred SetSendTimeout after an Add that failed, does not
// add the kind: its workflows are not run, as those of any kind that is not added, and the run does not panic
func TestWorkflowRunnerSettingOfAKindNotAddedDoesNotAddIt(t *testing.T) {
	send := func(context.Context, db.WorkflowEffect) (any, error) { return nil, nil }
	_, w, m := bellRunner(t, send)
	id := ringing(t, w, m, "site", belfry{}, 0)
	require.NoError(t, db.AddWorkflowEvent(t.Context(), w, id, "ring", nil, 0))

	r := db.NewWorkflowRunner(w)
	require.Error(t, r.Add(db.KindOf(m), map[string]db.SendEffect{"gong": send}), "the kind has no effect gong")
	r.SetSendTimeout(db.KindOf(m), time.Second)
	r.SetSendLimit(db.KindOf(m), 1)
	r.OnMoved(db.KindOf(m), func(context.Context, db.WorkflowMoved) { t.Error("a kind that is not added is not stepped") })

	var err error
	require.NotPanics(t, func() { err = r.Run(t.Context(), 5000) })
	assert.ErrorContains(t, err, "not added to the runner")
}

// An OnMoved func that panics is logged, and stops no other OnMoved func and no other workflow of the run
func TestWorkflowRunnerGoesOnAfterAnOnMovedFuncPanics(t *testing.T) {
	r, w, m := bellRunner(t, func(context.Context, db.WorkflowEffect) (any, error) { return nil, nil })
	told := map[string]bool{}
	r.OnMoved(db.KindOf(m), func(context.Context, db.WorkflowMoved) { panic("a bug in a func") })
	r.OnMoved(db.KindOf(m), func(_ context.Context, moved db.WorkflowMoved) { told[moved.ID] = true })
	for _, site := range []string{"one", "two"} {
		id := ringing(t, w, m, site, belfry{}, 0)
		require.NoError(t, db.AddWorkflowEvent(t.Context(), w, id, "ring", nil, 0))
	}

	require.NotPanics(t, func() { require.NoError(t, r.Run(t.Context(), 5000)) })
	assert.Len(t, told, 2, "the steps of each workflow are told to the func after the one that panicked")
}

// An effect that expired, of a workflow whose kind is not added to the runner, as one of a version that a deploy
// removed, is parked with no event: it is a failed effect of the health, and no run reads it again
func TestWorkflowRunnerParksAnExpiredEffectOfAKindNotAdded(t *testing.T) {
	r, w, m, _ := boxRunner(t, func(context.Context, db.WorkflowEffect) (any, error) { return nil, errors.New("503") })
	ctx := t.Context()
	id, err := db.StartWorkflow(ctx, w, m, db.WorkflowOf{SiteID: "site"}, box{Expires: 15_000}, 0)
	require.NoError(t, err)
	require.NoError(t, db.AddWorkflowEvent(ctx, w, id, "ring", nil, 1))
	_ = r.Run(ctx, 1000) // try 1 fails, and the bell expires at 15 s

	without := db.NewWorkflowRunner(w)
	_ = without.Run(ctx, 50_000)
	effect, err := w.Queries.GetWorkflowEffect(ctx, workflowdb.GetWorkflowEffectParams{WorkflowID: id, EffectKey: "2.0"})
	require.NoError(t, err)
	assert.Nil(t, effect.SentAt)
	assert.Equal(t, int64(253402300799999), effect.NextAttemptAt, "it is parked")
	assert.Equal(t, 0, boxOf(t, w, id).Failed, "its workflow gets no event, as the runner does not know the event of its kind")
	expired, err := w.Queries.ExpiredWorkflowEffects(ctx, workflowdb.ExpiredWorkflowEffectsParams{Now: 1 << 50, Limit: 10})
	require.NoError(t, err)
	assert.Empty(t, expired)
	assert.EqualValues(t, 1, without.Health().Failed)
}

// sweeper is a workflow that a schedule triggers each 10 minutes, as a cron job: it sends its sweep, waits for how it
// went, and ends
const sweeper = `
name: sweeper
version: 1
start: start
triggers:
  schedule:
    cron: "@every 10m"
    label: Each 10 minutes
events:
  swept:
    label: The sweep is done
  not_swept:
    label: The sweep failed
effects:
  sweep:
    description: Sweep
    sent: swept
    failed: not_swept
states:
  start:
    task: start
    effects: [sweep]
    next:
      started: sweeping
  sweeping:
    on:
      swept: done
      not_swept: failed
    after: 1h
    then: failed
  done:
    end: true
  failed:
    end: true
`

// The runner starts a workflow of a kind with a schedule trigger at each time of the schedule, as a workflow of the
// server, and not at its first run. While one is open, it starts no other.
func TestWorkflowRunnerStartsAWorkflowByItsSchedule(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	w, ctx := controlDB.Workflows, t.Context()
	m, err := workflow.Load([]byte(sweeper), workflow.Funcs[struct{}]{Tasks: map[string]workflow.Task[struct{}]{
		"start": func(*struct{}, workflow.Input) (workflow.Result, error) {
			return workflow.Result{Outcome: "started", Sends: []workflow.Send{{Effect: "sweep"}}}, nil
		}}})
	require.NoError(t, err)
	sweeps, hold := 0, false
	r := db.NewWorkflowRunner(w)
	require.NoError(t, r.Add(db.KindOf(m), map[string]db.SendEffect{"sweep": func(context.Context, db.WorkflowEffect) (any, error) {
		if hold {
			return nil, &db.EffectError{Err: errors.New("busy"), After: time.Hour}
		}
		sweeps++
		return nil, nil
	}}))
	r.SetSendTimeout(db.KindOf(m), time.Second)
	const minute = int64(60_000)
	started := func() []*workflowdb.Workflow {
		rows, err := w.Queries.SiteWorkflowsOfRange(ctx, workflowdb.SiteWorkflowsOfRangeParams{SiteID: "", Kind: "sweeper", To: 1 << 50, Limit: 100})
		require.NoError(t, err)
		return rows
	}

	require.NoError(t, r.Run(ctx, 0))
	require.NoError(t, r.Run(ctx, 9*minute))
	require.Empty(t, started(), "none at the first run, or before the schedule's time")

	require.NoError(t, r.Run(ctx, 10*minute))
	require.NoError(t, r.Run(ctx, 15*minute))
	require.Len(t, started(), 1, "one at its time, and no other before the next time")
	assert.Equal(t, 1, sweeps)
	assert.Equal(t, "done", started()[0].State)
	assert.NotNil(t, started()[0].EndedAt)

	hold = true
	require.NoError(t, r.Run(ctx, 20*minute))
	require.NoError(t, r.Run(ctx, 30*minute))
	require.Len(t, started(), 2, "none at 30 minutes, as the one of 20 minutes is still open")
}
