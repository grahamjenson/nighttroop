package sitecollections

import (
	"context"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/server/components/site_templ/site_data_templ"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/httputils"
)

// identityNames are the names of the site's identities by ID, to say whose a workflow is
func identityNames(ctx context.Context, siteContext *httputils.SiteContext) (map[int64]string, error) {
	identities, err := siteContext.ControlDB.Queries.AllSiteIdentities(ctx, controldb.AllSiteIdentitiesParams{SiteID: siteContext.SiteID})
	names := map[int64]string{}
	for _, identity := range identities {
		names[identity.ID] = identity.Name
	}
	return names, err
}

// WorkflowsHandler is the workflows of the site, as the alarms of each identity and the syncs of each connector, for
// its admins to look at: a summary of each kind, then the one that started last first, of one kind with the type, only
// those with the search in their ID, and only those that failed with the order failed. The site is the one of the request's context, so it gives no workflow of another site.
func WorkflowsHandler(w http.ResponseWriter, r *http.Request) {
	siteContext := coldStorageAdmin(w, r)
	if siteContext == nil {
		return
	}
	query, herr := apiutils.QueryFromParams(r.URL.Query())
	if herr != nil {
		writeError(w, r, siteContext.AcceptType, herr)
		return
	}
	params := workflowdb.SearchSiteWorkflowsParams{SiteID: siteContext.SiteID, Type: query.Type, Search: query.Search, Skip: query.Skip, Limit: query.Limit}
	if query.Order != nil && *query.Order == db.FailedOrder {
		params.Failed = 1
	}
	rows, err := siteContext.ControlDB.Workflows.Queries.SearchSiteWorkflows(r.Context(), params)
	var names map[int64]string
	if err == nil {
		names, err = identityNames(r.Context(), siteContext)
	}
	var summaries []*db.WorkflowSummary
	if err == nil {
		summaries, err = siteContext.ControlDB.WorkflowSummaries(r.Context(), &siteContext.SiteID)
	}
	workflows, herr := apiutils.Searched(rows, err, "workflows", func(row *workflowdb.SearchSiteWorkflowsRow) *sitemodels.Workflow {
		model := sitemodels.WorkflowFromDB(&row.Workflow, names)
		model.FailedEffects = row.FailedEffects
		return model
	})
	if herr != nil {
		writeError(w, r, siteContext.AcceptType, herr)
		return
	}
	WriteResponse(w, r, siteContext, http.StatusOK, workflows, site_data_templ.Workflows(workflows, summaries, query), true)
}

// WorkflowHandler is one workflow of the site, in a modal, for its admins to follow: what its kind is, where it is,
// its newest steps in words and how its newest effects went. A workflow of another site is not found.
func WorkflowHandler(w http.ResponseWriter, r *http.Request) {
	siteContext := coldStorageAdmin(w, r)
	if siteContext == nil {
		return
	}
	ctx, controlDB := r.Context(), siteContext.ControlDB
	row, err := controlDB.Workflows.Queries.GetSiteWorkflow(ctx, workflowdb.GetSiteWorkflowParams{ID: chi.URLParam(r, "id"), SiteID: siteContext.SiteID})
	var names map[int64]string
	if err == nil {
		names, err = identityNames(ctx, siteContext)
	}
	model, herr := apiutils.Found(row, err, "workflow", func(row *workflowdb.Workflow) *sitemodels.Workflow { return sitemodels.WorkflowFromDB(row, names) })
	if herr == nil && model == nil {
		herr = apiutils.ErrNotFound
	}
	if herr == nil {
		model.WorkflowStory, err = controlDB.WorkflowStory(ctx, row, time.Now())
		_, herr = apiutils.Found(row, err, "workflow", func(row *workflowdb.Workflow) *sitemodels.Workflow { return model })
	}
	if herr != nil {
		writeError(w, r, siteContext.AcceptType, herr)
		return
	}
	WriteResponse(w, r, siteContext, http.StatusOK, model, site_data_templ.WorkflowModal(model), false)
}
