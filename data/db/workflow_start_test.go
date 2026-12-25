package db_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/testutils"
	"nighttroop.t1d.nz/utils/workflow"
	"nighttroop.t1d.nz/utils/workflow/examples"
)

// A workflow with no site is a workflow of the server, as a control admin's link: a thing of the server has one
// open workflow of a kind, as a thing of a site does
func TestWorkflowOfTheServerStartsWithNoSite(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx, w := t.Context(), controlDB.Workflows
	m, err := examples.AlarmMachine()
	require.NoError(t, err)

	id, err := db.StartWorkflow(ctx, w, m, db.WorkflowOf{IdentityID: 1}, examples.Alarm{Below: 70}, 0)
	require.NoError(t, err)
	_, err = db.StartWorkflow(ctx, w, m, db.WorkflowOf{IdentityID: 1}, examples.Alarm{Below: 70}, 0)
	require.ErrorIs(t, err, db.ErrWorkflowOpen)
	again, err := db.AddWorkflowEventOrStart(ctx, w, m, db.WorkflowOf{IdentityID: 1}, "reading", nil, 0)
	require.NoError(t, err)
	require.Equal(t, id, again)

	open, err := w.Queries.OpenWorkflows(ctx, workflowdb.OpenWorkflowsParams{Kind: m.Definition.Name, Limit: 10})
	require.NoError(t, err)
	require.Len(t, open, 1)
	require.Empty(t, open[0].SiteID)
}

// A workflow's ID is its kind, "_" and 8 random letters and digits, which fits the ID column for the longest name a
// workflow can have, and is different each time
func TestWorkflowIDIsItsKindAndRandom(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx := t.Context()
	m, err := examples.AlarmMachine()
	require.NoError(t, err)

	id, err := db.StartWorkflow(ctx, controlDB.Workflows, m, db.WorkflowOf{SiteID: "abcdefgh", IdentityID: 1}, examples.Alarm{Below: 70}, 0)
	require.NoError(t, err)
	require.Regexp(t, `^`+m.Definition.Name+`_[A-Za-z0-9]{8}$`, id)

	longest := db.WorkflowID(strings.Repeat("a", workflow.MaxNameLength))
	require.Len(t, longest, 36)
	require.NotEqual(t, longest, db.WorkflowID(strings.Repeat("a", workflow.MaxNameLength)))
}

// Each workflow that the server runs says in its YAML what starts it (triggers:), so its diagram shows it, and no
// workflow starts for a cause that only the Go code has
func TestEachWorkflowOfTheServerSaysWhatStartsIt(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	definitions := controlDB.WorkflowRunner.Definitions()
	require.NotEmpty(t, definitions)
	for _, d := range definitions {
		require.NotNil(t, d.Triggers, "workflow %s has no triggers", d.Name)
	}
}
