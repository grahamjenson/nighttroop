package connectors_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/testutils"
)

// A sync's row keeps the wait, and whether a failure turns it off, that its workflow decided (utils/syncing), or keeps
// its wait when it is given none
func TestASyncsRowKeepsTheWaitItsWorkflowDecided(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	q, ctx, siteID, typ := controlDB.Queries, t.Context(), site.SiteDB.Subdomain, consts.ConnectorTypeNightscout
	require.NoError(t, q.CreateConnector(ctx, controldb.CreateConnectorParams{SiteID: siteID, Type: typ, Enabled: true}))
	get := func() *controldb.SiteConnector {
		s, err := q.GetConnector(ctx, controldb.GetConnectorParams{SiteID: siteID, Type: typ})
		require.NoError(t, err)
		return s
	}
	ms := int64(10)

	require.NoError(t, q.UpdateConnectorReportsFailure(ctx, controldb.UpdateConnectorReportsFailureParams{ErrorMessages: []string{"HTTP 500"}, Interval: new(int64(240)), ElapsedMs: &ms, SiteID: siteID, Type: typ}))
	require.Equal(t, int64(240), get().SyncIntervalSeconds)
	require.Equal(t, "error_response", get().SyncIntervalSecondsReason)
	require.True(t, get().Enabled)
	require.NoError(t, q.UpdateConnectorReportsFailure(ctx, controldb.UpdateConnectorReportsFailureParams{ErrorMessages: []string{"HTTP 500"}, ElapsedMs: &ms, SiteID: siteID, Type: typ}))
	require.Equal(t, int64(240), get().SyncIntervalSeconds, "no wait keeps the row's")

	require.NoError(t, q.UpdateConnectorReportsSuccess(ctx, controldb.UpdateConnectorReportsSuccessParams{Interval: new(int64(60)), ElapsedMs: &ms, SiteID: siteID, Type: typ}))
	require.Equal(t, int64(60), get().SyncIntervalSeconds)
	require.Equal(t, "default", get().SyncIntervalSecondsReason)

	require.NoError(t, q.UpdateConnectorReportsFailure(ctx, controldb.UpdateConnectorReportsFailureParams{ErrorMessages: []string{"HTTP 401"}, TurnOff: true, ElapsedMs: &ms, SiteID: siteID, Type: typ}))
	require.False(t, get().Enabled)
}
