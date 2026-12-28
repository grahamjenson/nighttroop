package controlcollections

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/a-h/templ"
	"github.com/go-chi/chi/v5"
	"github.com/grahamjenson/nighttroop/modules/workflow"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/models/controlmodels"
	"nighttroop.t1d.nz/server/components/control_templ/control_workflows_templ"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/httputils"
)

// workflowPageRows is the most steps, and the most effects, the page of one workflow shows: its newest
const workflowPageRows = 100

// effectParked is the next try of an effect that is not sent again (GiveUpWorkflowEffect, ParkWorkflowEffect)
const effectParked = 253402300799999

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

func (s *WorkflowsCollection) SearchRows(ctx context.Context, query *apiutils.Query, controlContext *httputils.ControlContext) ([]*workflowdb.Workflow, error) {
	return controlContext.ControlDB.Workflows.Queries.SearchWorkflows(ctx, controlmodels.QueryToSearchWorkflows(query))
}

func (s *WorkflowsCollection) SearchHTMXResponse(models []*controlmodels.Workflow, query *apiutils.Query) templ.Component {
	return control_workflows_templ.WorkflowsTable(models, query)
}

func (s *WorkflowsCollection) GetRow(ctx context.Context, id string, controlContext *httputils.ControlContext) (*workflowdb.Workflow, error) {
	return controlContext.ControlDB.Workflows.Queries.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: id})
}

// PageHandler is one workflow, in a modal: what its kind is, where it is, its newest steps in words and how its
// newest effects went. It shows no context, payload or result, which can have a person's data.
func (s *WorkflowsCollection) PageHandler(w http.ResponseWriter, r *http.Request) {
	ctx, controlContext, acceptType := r.Context(), httputils.GetControlContext(r.Context()), httputils.GetAcceptType(r)
	model, herr := get(ctx, s, chi.URLParam(r, "id"), controlContext)
	if herr == nil && model == nil {
		herr = apiutils.ErrNotFound
	}
	if herr != nil {
		WriteError(w, r, acceptType, herr)
		return
	}
	queries := controlContext.ControlDB.Workflows.Queries
	definition := controlContext.ControlDB.WorkflowRunner.Definition(model.Kind, model.Version)
	if definition != nil {
		model.Description = definition.Description
	}
	records, err := queries.WorkflowRecords(ctx, workflowdb.WorkflowRecordsParams{WorkflowID: model.ID, Limit: workflowPageRows})
	model.Steps, herr = apiutils.Searched(records, err, s.GetName(), func(row *workflowdb.WorkflowRecord) *controlmodels.WorkflowStep {
		return &controlmodels.WorkflowStep{Seq: row.Seq, At: row.OccurredAt, Lines: stepLines(definition, row)}
	})
	if herr == nil {
		effects, err := queries.WorkflowEffectsOf(ctx, workflowdb.WorkflowEffectsOfParams{WorkflowID: model.ID, Limit: workflowPageRows})
		model.Effects, herr = apiutils.Searched(effects, err, s.GetName(), effectModel)
	}
	if herr != nil {
		WriteError(w, r, acceptType, herr)
		return
	}
	WriteResponse(w, r, acceptType, http.StatusOK, model, control_workflows_templ.WorkflowModal(model))
}

// stepLines are a step in words, by the definition of its workflow (Explain). A step of a version that is not added,
// or one that cannot be read, has only the states it moved from and to.
func stepLines(definition *workflow.Definition, row *workflowdb.WorkflowRecord) []string {
	var record workflow.Record
	if definition == nil || json.Unmarshal([]byte(row.RecordJson), &record) != nil {
		return []string{fmt.Sprintf("%s moved to %s", row.FromState, row.ToState)}
	}
	return definition.Explain(record)
}

func effectModel(row *workflowdb.WorkflowEffect) *controlmodels.WorkflowEffect {
	status := "waiting"
	if row.SentAt != nil {
		status = "sent"
	} else if row.NextAttemptAt >= effectParked {
		status = "failed"
	}
	return &controlmodels.WorkflowEffect{Key: row.EffectKey, Name: row.Name, Status: status, Attempts: row.Attempts,
		OccurredAt: row.OccurredAt, SentAt: row.SentAt}
}
