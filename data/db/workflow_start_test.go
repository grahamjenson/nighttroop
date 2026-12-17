package db_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/testutils"
	"nighttroop.t1d.nz/utils/workflow/examples"
)

// The schema takes a workflow with no site, but none is started: a start with no site ID is refused before the DB is
// written, by a start or by an event that starts one
func TestWorkflowStartNeedsASite(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx, w := t.Context(), controlDB.Workflows
	m, err := examples.AlarmMachine()
	require.NoError(t, err)

	_, err = db.StartWorkflow(ctx, w, m, db.WorkflowOf{IdentityID: 1}, examples.Alarm{Below: 70}, 0)
	require.ErrorContains(t, err, "site ID cannot be empty")
	_, err = db.AddWorkflowEventOrStart(ctx, w, m, db.WorkflowOf{IdentityID: 1}, examples.Alarm{Below: 70}, "reading", nil, 0)
	require.ErrorContains(t, err, "site ID cannot be empty")

	open, err := w.Queries.OpenWorkflows(ctx, workflowdb.OpenWorkflowsParams{Kind: m.Definition.Name, Limit: 10})
	require.NoError(t, err)
	require.Empty(t, open)
}
