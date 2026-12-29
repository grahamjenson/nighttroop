package controlcollections

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/models/controlmodels"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/testutils"
)

// The control site searches the workflows by a part of their ID, which starts with their kind, and by their site.
// The page of one workflow says what it is and has its steps in words, the newest first, and how its effects went.
// It does not have the context of the workflow, which can have a person's data.
func TestWorkflowsAreSearchedAndFollowed(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx := httputils.CreateControlContext(t.Context(), controlDB, "", httputils.HTTPActionRead)
	controlContext, s := httputils.GetControlContext(ctx), &WorkflowsCollection{}
	controlDB.WorkflowRunner.Clock = nil
	now := time.Now().UnixMilli()
	require.NoError(t, controlDB.WorkflowRunner.Run(ctx, now))
	require.NoError(t, controlDB.WorkflowRunner.Run(ctx, now+60_000))

	all, err := s.SearchRows(ctx, &apiutils.Query{Limit: 100}, controlContext)
	require.NoError(t, err)
	trims, err := s.SearchRows(ctx, &apiutils.Query{Limit: 100, Search: new("trim_logs")}, controlContext)
	require.NoError(t, err)
	require.NotEmpty(t, trims)
	require.Less(t, len(trims), len(all), "each job has a workflow, and the search keeps only those of one")
	for _, row := range trims {
		require.Equal(t, "trim_logs", row.Workflow.Kind)
		require.Zero(t, row.FailedEffects)
	}
	ofKind, err := s.SearchRows(ctx, &apiutils.Query{Limit: 100, Type: new("trim_logs")}, controlContext)
	require.NoError(t, err)
	require.Len(t, ofKind, len(trims), "the type keeps the workflows of one kind")
	other, err := s.SearchRows(ctx, &apiutils.Query{Limit: 100, SiteID: new("another")}, controlContext)
	require.NoError(t, err)
	require.Empty(t, other, "the workflows of the server are not those of a site")

	get := func(id string, accept ...string) *httptest.ResponseRecorder {
		route := chi.NewRouteContext()
		route.URLParams.Add("id", id)
		r := httptest.NewRequest(http.MethodGet, "/workflows/"+id, nil).WithContext(context.WithValue(ctx, chi.RouteCtxKey, route))
		r.Header.Set("Accept", cmp.Or(strings.Join(accept, ""), "application/json"))
		w := httptest.NewRecorder()
		s.PageHandler(w, r)
		return w
	}
	require.Equal(t, http.StatusNotFound, get("no_such_workflow").Code)
	w := get(trims[0].Workflow.ID)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotContains(t, w.Body.String(), "context")
	var body struct{ Result controlmodels.Workflow }
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body), w.Body.String())
	page := body.Result
	require.Contains(t, page.Description, "trims the logs DB")
	require.NotEmpty(t, page.Steps)
	require.Equal(t, trims[0].Workflow.Seq, page.Steps[0].Seq, "the newest step is first")
	last := page.Steps[len(page.Steps)-1]
	require.Contains(t, last.Lines[0], "as the workflow started")
	require.NotEmpty(t, page.Effects)
	require.Equal(t, "sent", page.Effects[0].Status)

	// Its numbers, and each step with the state it ended in and its moves, for the page to mark them in the picture
	require.Equal(t, trims[0].Workflow.Seq, page.StepCount)
	require.Equal(t, len(page.Effects), page.Sent)
	require.Zero(t, page.NotSent)
	require.Equal(t, trims[0].Workflow.State, page.Steps[0].To, "the newest step ended where the workflow is")
	require.Contains(t, last.Moves, "start>trimming")
	require.NotContains(t, w.Body.String(), "<svg", "the picture is not in the JSON")

	// The page has the picture of the kind, with each state by its name, and each step with its moves
	html := get(trims[0].Workflow.ID, "text/html").Body.String()
	for _, part := range []string{`id="workflow--picture"`, `class="wf-diagram" data-workflow="trim_logs"`, `data-state="trimming"`,
		`data-wf-moves="&gt;start,start&gt;trimming"`, `id="workflow--summary--steps"`} {
		require.Contains(t, html, part)
	}
}

// The page has a summary of each kind: how many workflows it has, how many are open and how many failed. A workflow
// failed if it ended in the state failed, or has an effect that was not sent. The order failed keeps only those,
// each with the count of its effects that were not sent.
func TestWorkflowsAreSummarisedAndTheFailedAreFound(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx := httputils.CreateControlContext(t.Context(), controlDB, "", httputils.HTTPActionRead)
	controlContext, s, q := httputils.GetControlContext(ctx), &WorkflowsCollection{}, controlDB.Workflows.Queries
	create := func(id, site, state string, ended *int64) {
		require.NoError(t, q.CreateWorkflow(ctx, workflowdb.CreateWorkflowParams{ID: id, Kind: "alarming", Version: 1, SiteID: site, IdentityID: int64(len(id)),
			Subject: id, State: state, ContextJson: `{}`, Seq: 1, StartedAt: 1000, UpdatedAt: 1000, EndedAt: ended}))
	}
	create("alarming_open", "mine", "waiting", nil)
	create("alarming_done", "mine", "done", new(int64(2000)))
	create("alarming_failed", "mine", "failed", new(int64(2000)))
	create("alarming_unsent", "theirs", "waiting", nil)
	require.NoError(t, q.CreateWorkflowEffect(ctx, workflowdb.CreateWorkflowEffectParams{WorkflowID: "alarming_unsent", EffectKey: "1.0", Name: "push", OccurredAt: 1000}))
	parked, err := q.ParkWorkflowEffect(ctx, workflowdb.ParkWorkflowEffectParams{WorkflowID: "alarming_unsent", EffectKey: "1.0"})
	require.NoError(t, err)
	require.EqualValues(t, 1, parked)

	summaries, err := controlDB.WorkflowSummaries(ctx, nil)
	require.NoError(t, err)
	require.Len(t, summaries, 1)
	require.Equal(t, db.WorkflowSummary{Kind: "alarming", Description: summaries[0].Description, Total: 4, Open: 2, Failed: 2, LastStartedAt: 1000, KeepHours: 2160}, *summaries[0])
	require.Contains(t, summaries[0].Description, "The alarms of one identity")
	require.NotContains(t, summaries[0].Description, ". ", "the description is one sentence")
	mine, err := controlDB.WorkflowSummaries(ctx, new("mine"))
	require.NoError(t, err)
	require.Equal(t, []int64{3, 1, 1}, []int64{mine[0].Total, mine[0].Open, mine[0].Failed})

	failed, err := s.SearchRows(ctx, &apiutils.Query{Limit: 100, Order: new(db.FailedOrder)}, controlContext)
	require.NoError(t, err)
	found := map[string]int64{}
	for _, row := range failed {
		found[row.Workflow.ID] = row.FailedEffects
	}
	require.Equal(t, map[string]int64{"alarming_failed": 0, "alarming_unsent": 1}, found)
}
