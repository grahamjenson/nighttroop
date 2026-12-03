package connectors

import (
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/testutils"
)

// The control DB takes any connector type, so the code is what stops one it does not know: none is made by a name
// that is not a type, and a connector stored with one is not synced as if it worked, but fails with an error that
// its Connectors page shows
func TestAConnectorOfATypeTheCodeDoesNotKnowIsNotRun(t *testing.T) {
	_, err := consts.NewConnectorTypeFromString("tidepool")
	require.Error(t, err)
	require.False(t, consts.ConnectorType("tidepool").Known())
	for _, known := range consts.ConnectorTypes {
		named, err := consts.NewConnectorTypeFromString(string(known))
		require.NoError(t, err)
		require.Equal(t, known, named)
	}

	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	q, ctx, siteID, unknown := controlDB.Queries, t.Context(), site.SiteDB.Subdomain, consts.ConnectorType("tidepool")
	require.NoError(t, q.CreateConnector(ctx, controldb.CreateConnectorParams{SiteID: siteID, Type: unknown, Enabled: true}))
	jobs := SetupConnectorJobManager(cfg, controlDB)
	err = jobs.SyncUserData(&ConnectorJobInfo{SiteID: siteID, Type: unknown, ctx: ctx})
	require.ErrorContains(t, err, `unknown connector type "tidepool"`)
	stored, err := q.GetConnector(ctx, controldb.GetConnectorParams{SiteID: siteID, Type: unknown})
	require.NoError(t, err)
	require.NotNil(t, stored.LastFailedSync, "the failure is recorded on the connector")
}
