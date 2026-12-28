package controlcollections

import (
	"context"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/models/controlmodels"
	"nighttroop.t1d.nz/server/components/control_templ/control_workflows_templ"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/httputils"
)

// WorkflowsCollection lets control identities see the workflows of every site and of the server, and follow the
// steps of each one in words
type WorkflowsCollection struct{}

func (s *WorkflowsCollection) GetName() string {
	return "workflows"
}

// GetRoute is where the collection is in its URL, /workflows
func (s *WorkflowsCollection) GetRoute() string {
	return "workflows"
}

func (s *WorkflowsCollection) ToModel(row *workflowdb.Workflow) *controlmodels.Workflow {
	return controlmodels.WorkflowFromDB(row)
}

// SearchRows are one page of the workflows, each with how many of its effects were not sent: of one kind with the
// query's type, and only those that failed with its order failed
func (s *WorkflowsCollection) SearchRows(ctx context.Context, query *apiutils.Query, controlContext *httputils.ControlContext) ([]*workflowdb.SearchWorkflowsRow, error) {
	params := controlmodels.QueryToSearchWorkflows(query)
	if query.Order != nil && *query.Order == db.FailedOrder {
		params.Failed = 1
	}
	return controlContext.ControlDB.Workflows.Queries.SearchWorkflows(ctx, params)
}

// SearchHandler is the page of the workflows: a summary of each kind, then one page of the workflows, the one that
// started last first. An API client gets the workflows.
func (s *WorkflowsCollection) SearchHandler(w http.ResponseWriter, r *http.Request) {
	ctx, controlContext, acceptType := r.Context(), httputils.GetControlContext(r.Context()), httputils.GetAcceptType(r)
	query, herr := apiutils.QueryFromParams(r.URL.Query())
	if herr != nil {
		WriteError(w, r, acceptType, herr)
		return
	}
	rows, err := s.SearchRows(ctx, query, controlContext)
	var summaries []*db.WorkflowSummary
	if err == nil {
		summaries, err = controlContext.ControlDB.WorkflowSummaries(ctx, query.SiteID)
	}
	models, herr := apiutils.Searched(rows, err, s.GetName(), func(row *workflowdb.SearchWorkflowsRow) *controlmodels.Workflow {
		model := s.ToModel(&row.Workflow)
		model.FailedEffects = row.FailedEffects
		return model
	})
	if herr != nil {
		WriteError(w, r, acceptType, herr)
		return
	}
	WriteResponse(w, r, acceptType, http.StatusOK, models, control_workflows_templ.WorkflowsTable(models, summaries, query))
}

func (s *WorkflowsCollection) GetRow(ctx context.Context, id string, controlContext *httputils.ControlContext) (*workflowdb.Workflow, error) {
	return controlContext.ControlDB.Workflows.Queries.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: id})
}

// PageHandler is one workflow, in a modal: what its kind is, where it is, its newest steps in words and how its
// newest effects went. It shows no context, payload or result, which can have a person's data.
func (s *WorkflowsCollection) PageHandler(w http.ResponseWriter, r *http.Request) {
	ctx, controlContext, acceptType := r.Context(), httputils.GetControlContext(r.Context()), httputils.GetAcceptType(r)
	row, err := s.GetRow(ctx, chi.URLParam(r, "id"), controlContext)
	model, herr := apiutils.Found(row, err, s.GetName(), s.ToModel)
	if herr == nil && model == nil {
		herr = apiutils.ErrNotFound
	}
	if herr == nil {
		model.WorkflowStory, err = controlContext.ControlDB.WorkflowStory(ctx, row, time.Now())
		_, herr = apiutils.Found(row, err, s.GetName(), s.ToModel)
	}
	if herr != nil {
		WriteError(w, r, acceptType, herr)
		return
	}
	WriteResponse(w, r, acceptType, http.StatusOK, model, control_workflows_templ.WorkflowModal(model))
}
