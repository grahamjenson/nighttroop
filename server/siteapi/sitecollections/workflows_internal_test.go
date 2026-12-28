package sitecollections

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/testutils"
)

// A site's admin sees the workflows of the site only: not those of another site, nor of the server, in the list or
// by their ID. An identity that is not an admin sees none. The page has no context and no site ID.
func TestASiteSeesOnlyItsOwnWorkflows(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	siteID, q := site.SiteDB.Subdomain, controlDB.Workflows.Queries
	_, siteModel, err := controlDB.GetSite(t.Context(), siteID)
	require.NoError(t, err)
	for id, of := range map[string]string{"alarming_mine0001": siteID, "alarming_other001": "anothersite", "trim_logs_server1": ""} {
		require.NoError(t, q.CreateWorkflow(t.Context(), workflowdb.CreateWorkflowParams{ID: id, Kind: id[:len(id)-9], Version: 1, SiteID: of,
			State: "waiting", ContextJson: `{"secret":"a person's data"}`, Seq: 1, StartedAt: 1000, UpdatedAt: 1000}))
		require.NoError(t, q.CreateWorkflowRecord(t.Context(), workflowdb.CreateWorkflowRecordParams{WorkflowID: id, Seq: 1, ToState: "waiting", RecordJson: `[]`, OccurredAt: 1000}))
	}
	get := func(role consts.IdentityRole, path, id string, handler http.HandlerFunc) *httptest.ResponseRecorder {
		ctx := httputils.CreateSiteContext(context.Background(), cfg, controlDB, site.SiteDB, siteModel, siteID, "", httputils.HTTPActionRead, httputils.AcceptTypeJSON, httputils.ContentTypeJSON)
		ctx = httputils.SetIdentityModelInSiteContext(ctx, &controldb.SiteIdentity{Name: "admin", Role: role})
		route := chi.NewRouteContext()
		route.URLParams.Add("id", id)
		w := httptest.NewRecorder()
		handler(w, httptest.NewRequest(http.MethodGet, path, nil).WithContext(context.WithValue(ctx, chi.RouteCtxKey, route)))
		return w
	}

	list := get(consts.IdentityRoleAdmin, "/data/workflows", "", WorkflowsHandler)
	require.Equal(t, http.StatusOK, list.Code, list.Body.String())
	require.Contains(t, list.Body.String(), "alarming_mine0001")
	for _, hidden := range []string{"alarming_other001", "trim_logs_server1", "anothersite", "secret", siteID} {
		require.NotContains(t, list.Body.String(), hidden)
	}
	none := get(consts.IdentityRoleAdmin, "/data/workflows?search=trim", "", WorkflowsHandler)
	require.NotContains(t, none.Body.String(), "alarming_mine0001", "the search keeps only the workflows with the text in their ID")

	mine := get(consts.IdentityRoleAdmin, "/data/workflows/alarming_mine0001", "alarming_mine0001", WorkflowHandler)
	require.Equal(t, http.StatusOK, mine.Code, mine.Body.String())
	require.Contains(t, mine.Body.String(), " moved to waiting")
	require.NotContains(t, mine.Body.String(), "secret")
	for _, id := range []string{"alarming_other001", "trim_logs_server1", "no_such_workflow"} {
		require.Equal(t, http.StatusNotFound, get(consts.IdentityRoleAdmin, "/data/workflows/"+id, id, WorkflowHandler).Code, id)
	}
	require.Equal(t, http.StatusForbidden, get(consts.IdentityRoleUser, "/data/workflows", "", WorkflowsHandler).Code)
	require.Equal(t, http.StatusForbidden, get(consts.IdentityRoleUser, "/data/workflows/alarming_mine0001", "alarming_mine0001", WorkflowHandler).Code)
}
