package controlcollections

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"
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
		require.Equal(t, "trim_logs", row.Kind)
	}
	other, err := s.SearchRows(ctx, &apiutils.Query{Limit: 100, SiteID: new("another")}, controlContext)
	require.NoError(t, err)
	require.Empty(t, other, "the workflows of the server are not those of a site")

	get := func(id string) *httptest.ResponseRecorder {
		route := chi.NewRouteContext()
		route.URLParams.Add("id", id)
		r := httptest.NewRequest(http.MethodGet, "/workflows/"+id, nil).WithContext(context.WithValue(ctx, chi.RouteCtxKey, route))
		r.Header.Set("Accept", "application/json")
		w := httptest.NewRecorder()
		s.PageHandler(w, r)
		return w
	}
	require.Equal(t, http.StatusNotFound, get("no_such_workflow").Code)
	w := get(trims[0].ID)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotContains(t, w.Body.String(), "context")
	var body struct{ Result controlmodels.Workflow }
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body), w.Body.String())
	page := body.Result
	require.Contains(t, page.Description, "trims the logs DB")
	require.NotEmpty(t, page.Steps)
	require.Equal(t, trims[0].Seq, page.Steps[0].Seq, "the newest step is first")
	last := page.Steps[len(page.Steps)-1]
	require.Contains(t, last.Lines[0], "as the workflow started")
	require.NotEmpty(t, page.Effects)
	require.Equal(t, "sent", page.Effects[0].Status)
}

// A step of a workflow whose version the server no longer has is shown by its states only, and an effect is sent,
// waits for a try, or is not sent again
func TestWorkflowStepsAndEffectsWithNoDefinition(t *testing.T) {
	require.Equal(t, []string{"waiting moved to done"}, stepLines(nil, &workflowdb.WorkflowRecord{FromState: "waiting", ToState: "done"}))
	require.Equal(t, "sent", effectModel(&workflowdb.WorkflowEffect{SentAt: new(int64(1))}).Status)
	require.Equal(t, "waiting", effectModel(&workflowdb.WorkflowEffect{NextAttemptAt: 5}).Status)
	require.Equal(t, "failed", effectModel(&workflowdb.WorkflowEffect{NextAttemptAt: effectParked}).Status)
}
