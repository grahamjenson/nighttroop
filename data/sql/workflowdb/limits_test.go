package workflowdb_test

import (
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/testutils"
)

// Only data/db writes the workflow DB, each row for one site, so its limits refuse what no workflow writes, such as a
// site ID longer than a site's. Each column's least and most are written, and just past them. Each workflow the
// recipe writes has ended, so the one open workflow of a kind of a thing does not refuse it.
func TestWorkflowLimits(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	q, now, id := controlDB.Workflows.Queries, time.Now().UnixMilli(), strconv.Itoa
	ctx := t.Context()
	require.NoError(t, q.CreateWorkflow(ctx, workflowdb.CreateWorkflowParams{ID: "parent", Kind: "alarm", Version: 1, SiteID: "site",
		State: "watching", ContextJson: "{}", Seq: 1, StartedAt: now, UpdatedAt: now, EnteredAt: now}))
	testutils.CheckColumnLimits(t, workflowdb.ColumnLimits, map[string]testutils.LimitRecipe{
		"workflows": testutils.Recipe(func(i int) workflowdb.CreateWorkflowParams {
			return workflowdb.CreateWorkflowParams{ID: id(i), Kind: "alarm", Version: 1, SiteID: "site", IdentityID: int64(i), Subject: id(i),
				State: "watching", ContextJson: "{}", Seq: 1, EnteredAt: now, StartedAt: now, UpdatedAt: now, EndedAt: &now}
		}, q.CreateWorkflow),
		"workflow_records": testutils.Recipe(func(i int) workflowdb.CreateWorkflowRecordParams {
			return workflowdb.CreateWorkflowRecordParams{WorkflowID: "parent", Seq: int64(i + 1), ToState: "watching", RecordJson: "{}", OccurredAt: now}
		}, q.CreateWorkflowRecord),
		"workflow_events": testutils.Recipe(func(i int) workflowdb.CreateWorkflowEventParams {
			return workflowdb.CreateWorkflowEventParams{WorkflowID: "parent", Event: "reading", OccurredAt: now}
		}, q.CreateWorkflowEvent),
		"workflow_effects": testutils.Recipe(func(i int) workflowdb.CreateWorkflowEffectParams {
			return workflowdb.CreateWorkflowEffectParams{WorkflowID: "parent", EffectKey: id(i), Name: "push", OccurredAt: now}
		}, q.CreateWorkflowEffect, "Attempts", "SentAt", "ResultJson").As("NextAttemptAt", "OccurredAt"),
	})
}
