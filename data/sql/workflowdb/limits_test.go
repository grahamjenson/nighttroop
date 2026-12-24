package workflowdb_test

import (
	"strconv"
	"strings"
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
		// A run of a cron job is of the queue cron, and has no deduping key. The errors and the ID of a run that failed are bounded by the server
		"jobs": testutils.Recipe(func(i int) workflowdb.InsertSuccessfulCronJobParams {
			return workflowdb.InsertSuccessfulCronJobParams{Job: id(i), ConsumerFetchedAt: now}
		}, q.InsertSuccessfulCronJob, "Queue", "DedupingKey", "Errors", "RunID"),
		// The lists of a day's stats are bounded by the server
		"job_stats_daily": testutils.Recipe(func(i int) workflowdb.EnsureJobStatsDailyForGroupParams {
			return workflowdb.EnsureJobStatsDailyForGroupParams{DayQueueJob: "2026-01-01::cron::" + id(i)}
		}, testutils.NoResult(q.EnsureJobStatsDailyForGroup), "Errors", "FailedRunIdsJson"),
	})
}

// An effect's result is the payload of its workflow's next event, so an effect's payload and result take what an
// event's payload does: 16384 characters, and no more. A record keeps a step's event and its effects, so it takes more.
func TestWorkflowEffectTakesWhatAnEventDoes(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	q, ctx := controlDB.Workflows.Queries, t.Context()
	require.NoError(t, q.CreateWorkflow(ctx, workflowdb.CreateWorkflowParams{ID: "parent", Kind: "alarm", Version: 1, SiteID: "site",
		State: "watching", ContextJson: "{}", Seq: 1}))
	json := func(length int) *string { return new(`"` + strings.Repeat("a", length-2) + `"`) }
	for _, table := range []string{"workflow_events", "workflow_effects"} {
		require.Equal(t, 16384, workflowdb.ColumnLimits[table]["PayloadJson"].MaxLength, table)
	}
	require.Equal(t, 16384, workflowdb.ColumnLimits["workflow_effects"]["ResultJson"].MaxLength)
	require.Greater(t, workflowdb.ColumnLimits["workflow_records"]["RecordJson"].MaxLength, 2*16384)

	effect := func(key string, length int) error {
		return q.CreateWorkflowEffect(ctx, workflowdb.CreateWorkflowEffectParams{WorkflowID: "parent", EffectKey: key, Name: "email", PayloadJson: json(length)})
	}
	require.NoError(t, effect("most", 16384))
	require.ErrorContains(t, effect("more", 16385), "CHECK constraint failed")
	kept, err := q.GetWorkflowEffect(ctx, workflowdb.GetWorkflowEffectParams{WorkflowID: "parent", EffectKey: "most"})
	require.NoError(t, err)
	require.Len(t, *kept.PayloadJson, 16384)

	// Each query that writes a result: sent, to try again, and given up
	results := map[string]func(*string) error{
		"sent": func(result *string) error {
			return q.SentWorkflowEffect(ctx, workflowdb.SentWorkflowEffectParams{WorkflowID: "parent", EffectKey: "most", SentAt: 1, ResultJson: result})
		},
		"retry": func(result *string) error {
			return q.RetryWorkflowEffect(ctx, workflowdb.RetryWorkflowEffectParams{WorkflowID: "parent", EffectKey: "most", NextAttemptAt: 1, ResultJson: result})
		},
		"give up": func(result *string) error {
			return q.GiveUpWorkflowEffect(ctx, workflowdb.GiveUpWorkflowEffectParams{WorkflowID: "parent", EffectKey: "most", At: 1, ResultJson: result})
		},
	}
	for name, write := range results {
		require.NoError(t, write(json(16384)), name)
		kept, err := q.GetWorkflowEffect(ctx, workflowdb.GetWorkflowEffectParams{WorkflowID: "parent", EffectKey: "most"})
		require.NoError(t, err, name)
		require.Len(t, *kept.ResultJson, 16384, name)
		require.ErrorContains(t, write(json(16385)), "CHECK constraint failed", name)
	}
	// The event that carries the result to the workflow takes all of it
	require.NoError(t, q.CreateWorkflowEvent(ctx, workflowdb.CreateWorkflowEventParams{WorkflowID: "parent", Event: "sent", PayloadJson: json(16384)}))
}

// The schema takes a workflow with no site, for a workflow of the server, as a control admin's email link.
// What deletes a site's workflows, or reads them, does not find it, and it is the one open workflow of its kind.
func TestWorkflowOfTheServerNotOfASite(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	q, ctx := controlDB.Workflows.Queries, t.Context()
	server := workflowdb.CreateWorkflowParams{ID: "server", Kind: "verify", Version: 1, State: "waiting", ContextJson: "{}", Seq: 1}
	require.NoError(t, q.CreateWorkflow(ctx, server))
	ofSite := server
	ofSite.ID, ofSite.SiteID = "site", "site"
	require.NoError(t, q.CreateWorkflow(ctx, ofSite))
	second := server
	second.ID = "second"
	require.ErrorContains(t, q.CreateWorkflow(ctx, second), "UNIQUE constraint failed")

	open, err := q.GetOpenWorkflow(ctx, workflowdb.GetOpenWorkflowParams{Kind: "verify"})
	require.NoError(t, err)
	require.Equal(t, "server", open.ID)
	rows, err := q.SiteWorkflowsOfRange(ctx, workflowdb.SiteWorkflowsOfRangeParams{SiteID: "site", Kind: "verify", To: 1, Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "site", rows[0].ID)

	require.NoError(t, q.DeleteSiteWorkflows(ctx, workflowdb.DeleteSiteWorkflowsParams{SiteID: "site", Keep: "site"}))
	_, err = q.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: "site"})
	require.Error(t, err)
	_, err = q.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: "server"})
	require.NoError(t, err)
}
