package db_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/db"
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
