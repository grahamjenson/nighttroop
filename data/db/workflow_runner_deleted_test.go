package db_test

import (
	"bytes"
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/testutils"
)

// A workflow that is deleted while its effects are sent, as its site or its identity was, is not an error of the run:
// the effect that was being sent has no row to keep, and the effects after it are not sent
func TestWorkflowRunnerSendsNoEffectOfAWorkflowDeletedInTheRun(t *testing.T) {
	sends := 0
	var w *workflowdb.DB
	r, w, m := bellRunner(t, func(ctx context.Context, _ db.WorkflowEffect) (any, error) {
		sends++
		return nil, w.Queries.DeleteSiteWorkflows(ctx, workflowdb.DeleteSiteWorkflowsParams{SiteID: "site"})
	})
	logs := &bytes.Buffer{}
	testutils.UseLogHandler(t, slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelError}))
	id := ringing(t, w, m, "site", belfry{}, 0)
	require.NoError(t, db.AddWorkflowEvent(t.Context(), w, id, "ring", nil, 0))
	_, err := db.StepWorkflow(t.Context(), w, m, id, 0)
	require.NoError(t, err)

	require.NoError(t, r.Run(t.Context(), 5000))
	assert.Equal(t, 1, sends, "the second bell of the deleted workflow is not sent")
	assert.Empty(t, logs.String())

	t.Run("an expired effect of a workflow deleted since it was read", func(t *testing.T) {
		gone := ringing(t, w, m, "other", belfry{Expires: 1000}, 0)
		effect := bellOf(t, w, gone)
		require.NoError(t, w.Queries.DeleteSiteWorkflows(t.Context(), workflowdb.DeleteSiteWorkflowsParams{SiteID: "other"}))
		parked, err := r.Expire(t.Context(), effect, 5000)
		require.NoError(t, err)
		assert.False(t, parked)
	})
}
