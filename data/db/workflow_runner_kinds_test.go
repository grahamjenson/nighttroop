package db_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/workflowdb"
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
