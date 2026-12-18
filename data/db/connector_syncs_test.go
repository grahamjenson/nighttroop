package db_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/logsdb"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/syncing"
	"nighttroop.t1d.nz/utils/testutils"
)

// As the server starts, each connector that is on and has no sync workflow gets one, with the wait and last sync its
// row has, and one that has a workflow, or is off, gets none
func TestStartConnectorSyncs(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	q, ctx, siteID := controlDB.Queries, t.Context(), site.SiteDB.Subdomain
	for typ, enabled := range map[consts.ConnectorType]bool{consts.ConnectorTypeNightscout: true, consts.ConnectorTypeDexcom: true, consts.ConnectorTypeLibre: false} {
		require.NoError(t, q.CreateConnector(ctx, controldb.CreateConnectorParams{SiteID: siteID, Type: typ, Enabled: enabled}))
	}
	ms := int64(10)
	require.NoError(t, q.UpdateConnectorReportsFailure(ctx, controldb.UpdateConnectorReportsFailureParams{ErrorMessages: []string{"HTTP 500"},
		Interval: new(int64(240)), ElapsedMs: &ms, SiteID: siteID, Type: consts.ConnectorTypeNightscout}))
	require.NoError(t, controlDB.ConnectorSaved(ctx, siteID, consts.ConnectorTypeDexcom, true))

	started, err := controlDB.StartConnectorSyncs(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, started, "only the Nightscout connector had none")
	open := func(typ consts.ConnectorType) *workflowdb.Workflow {
		row, err := controlDB.Workflows.Queries.GetOpenWorkflow(ctx, workflowdb.GetOpenWorkflowParams{Kind: "connector_sync", SiteID: siteID, Subject: string(typ)})
		if err != nil {
			return nil
		}
		return row
	}
	require.NotNil(t, open(consts.ConnectorTypeNightscout))
	assert.Nil(t, open(consts.ConnectorTypeLibre))
	var c syncing.Sync
	require.NoError(t, json.Unmarshal([]byte(open(consts.ConnectorTypeNightscout).ContextJson), &c))
	assert.Equal(t, int64(240), c.Interval)
	assert.NotZero(t, c.LastAt)

	started, err = controlDB.StartConnectorSyncs(ctx)
	require.NoError(t, err)
	assert.Zero(t, started)
}

// A connector is logged as turned off only when its workflow turns it off, as its first sync failed: not when a sync
// that a person's save made old fails, and not when a sync finds the connector turned off already
func TestConnectorTurnedOffIsLoggedAsTheWorkflowTurnsItOff(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, siteID, typ := t.Context(), site.SiteDB.Subdomain, consts.ConnectorTypeDexcom
	var outcomes []string
	controlDB.ConnectorEffects.Sync = func(_ context.Context, e db.WorkflowEffect) (any, error) {
		var ask syncing.Ask
		require.NoError(t, json.Unmarshal(e.Payload, &ask))
		if ask.Sync == 1 { // the person saves while the first sync runs, so its failure is old
			require.NoError(t, controlDB.ConnectorSaved(ctx, siteID, typ, true))
		}
		outcome := outcomes[0]
		outcomes = outcomes[1:]
		return syncing.Result{Sync: ask.Sync, Outcome: outcome}, nil
	}
	logged := func() int {
		events, err := controlDB.Logs.Queries.SearchEvents(ctx, logsdb.SearchEventsParams{SiteID: &siteID, Search: new("connector_turned_off"), Limit: 10})
		require.NoError(t, err)
		return len(events)
	}
	run := func() string {
		require.NoError(t, controlDB.WorkflowRunner.Run(ctx, time.Now().UnixMilli()))
		row, err := controlDB.Workflows.Queries.GetOpenWorkflow(ctx, workflowdb.GetOpenWorkflowParams{Kind: "connector_sync", SiteID: siteID, Subject: string(typ)})
		require.NoError(t, err)
		return row.State
	}

	outcomes = []string{syncing.Failed, syncing.Off}
	require.NoError(t, controlDB.ConnectorSaved(ctx, siteID, typ, true))
	assert.Equal(t, "turned_off", run(), "the second sync found the connector turned off")
	assert.Zero(t, logged(), "the first sync's failure was old, and the second found it off already")

	outcomes = []string{syncing.Failed}
	require.NoError(t, controlDB.ConnectorSaved(ctx, siteID, typ, true))
	assert.Equal(t, "turned_off", run())
	assert.Equal(t, 1, logged(), "the first sync after the save failed, which turned it off")
}
