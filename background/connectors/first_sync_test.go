package connectors_test

import (
	"bytes"
	"database/sql"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/background/connectors"
	"nighttroop.t1d.nz/clients/dexcom_client"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/logsdb"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/security"
	"nighttroop.t1d.nz/utils/testutils"
)

func TestFailedFirstSyncDisablesTheSource(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	q, ctx, siteID, typ := controlDB.Queries, t.Context(), site.SiteDB.Subdomain, consts.ConnectorTypeDexcom
	controlDB.WorkflowRunner.Clock = nil
	connectors.SetupConnectorJobManager(cfg, controlDB)
	enc := func(s string) *string {
		v, err := cfg.Security.EncryptFor(security.PurposeConnector, siteID, s)
		require.NoError(t, err)
		return &v
	}
	get := func() *controldb.SiteConnector {
		s, err := q.GetConnector(ctx, controldb.GetConnectorParams{SiteID: siteID, Type: typ})
		require.NoError(t, err)
		return s
	}
	// The state of its sync workflow after a run at a time from now
	run := func(after time.Duration) string {
		require.NoError(t, controlDB.WorkflowRunner.Run(ctx, time.Now().Add(after).UnixMilli()))
		row, err := controlDB.Workflows.Queries.GetOpenWorkflow(ctx, workflowdb.GetOpenWorkflowParams{Kind: "connector_sync", SiteID: siteID, Subject: string(typ)})
		require.NoError(t, err)
		return row.State
	}
	// Only sites seen in the last day are synced
	now := time.Now().UnixMilli()
	require.NoError(t, q.UpdateSiteDateFlags(ctx, controldb.UpdateSiteDateFlagsParams{LastSeenAt: &now, ID: siteID}))

	// A new source with bad details: the first sync fails, turns syncing off and says why
	require.NoError(t, q.CreateConnector(ctx, controldb.CreateConnectorParams{SiteID: siteID, Type: typ, UrlOrUsernameEnc: enc("bad-user"), PasswordEnc: enc("pass"), Enabled: true}))
	require.NoError(t, controlDB.ConnectorSaved(ctx, siteID, typ, true))
	require.Equal(t, "turned_off", run(0))
	s := get()
	require.Nil(t, s.FirstSuccessfulSyncTime)
	require.False(t, s.Enabled)
	require.Equal(t, int64(120), s.SyncIntervalSeconds)
	require.Contains(t, s.PreviousSyncErrors[0], "The first sync failed, so syncing has been turned off")

	// The failure is in the logs DB's errors, and turning syncing off is an event, both for the site
	syncErrors, err := controlDB.Logs.Queries.SearchErrors(ctx, logsdb.SearchErrorsParams{SiteID: &siteID, Limit: 10})
	require.NoError(t, err)
	require.Len(t, syncErrors, 1)
	require.Equal(t, `{"kind":"connector","connector_type":"dexcom"}`, *syncErrors[0].Attributes)
	events, err := controlDB.Logs.Queries.SearchEvents(ctx, logsdb.SearchEventsParams{SiteID: &siteID, Limit: 10})
	require.NoError(t, err)
	require.Equal(t, "connector_turned_off", events[0].Name)

	// Saving working details clears the error, and the next sync is a first sync again. It has failed before, so it
	// waits out the doubled backoff rather than running at once.
	require.NoError(t, q.UpdateConnector(ctx, controldb.UpdateConnectorParams{SiteID: siteID, Type: typ, UrlOrUsernameEnc: enc(dexcom_client.TestValidUsername), Enabled: true}))
	require.NoError(t, controlDB.ConnectorSaved(ctx, siteID, typ, true))
	require.Equal(t, "backing_off", run(0))
	s = get()
	require.Nil(t, s.FirstSuccessfulSyncTime)
	require.Empty(t, s.PreviousSyncErrors)
	require.Equal(t, "waiting", run(2*time.Minute))
	s = get()
	require.NotNil(t, s.FirstSuccessfulSyncTime)
	require.True(t, s.Enabled)
	require.Equal(t, int64(60), s.SyncIntervalSeconds)

	// Deleting clears it, so a deleted source does not keep its first successful sync time, and ends its workflow
	require.NoError(t, q.DeleteConnector(ctx, controldb.DeleteConnectorParams{SiteID: siteID, Type: typ}))
	require.NoError(t, controlDB.ConnectorRemoved(ctx, siteID, typ))
	require.NoError(t, controlDB.WorkflowRunner.Run(ctx, time.Now().UnixMilli()))
	require.Nil(t, get().FirstSuccessfulSyncTime)
	_, err = controlDB.Workflows.Queries.GetOpenWorkflow(ctx, workflowdb.GetOpenWorkflowParams{Kind: "connector_sync", SiteID: siteID, Subject: string(typ)})
	require.ErrorIs(t, err, sql.ErrNoRows)
}

// Dexcom refusing a source's username or password is its owner's to fix on the Connectors page, which says why, so it is a
// warning and not an error, which would go to Sentry
func TestARefusedDexcomLoginIsAWarning(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	q, ctx, siteID, typ := controlDB.Queries, t.Context(), site.SiteDB.Subdomain, consts.ConnectorTypeDexcom
	jobs := connectors.SetupConnectorJobManager(cfg, controlDB)
	enc := func(s string) *string {
		v, err := cfg.Security.EncryptFor(security.PurposeConnector, siteID, s)
		require.NoError(t, err)
		return &v
	}
	var buf bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })

	require.NoError(t, q.CreateConnector(ctx, controldb.CreateConnectorParams{SiteID: siteID, Type: typ, UrlOrUsernameEnc: enc("bad-user"), PasswordEnc: enc("pass"), Enabled: true}))
	require.Error(t, jobs.RunConnector(ctx, connectors.ConnectorJobParams{SiteID: siteID, Type: typ}))
	require.Contains(t, buf.String(), `level=WARN msg="error syncing user data"`)
	require.NotContains(t, buf.String(), "level=ERROR")
}

// A production server never syncs the virtual source's made-up glucose, though a site has one saved, as a
// development, test or staging server does
func TestVirtualSourceIsNotSyncedInProduction(t *testing.T) {
	for _, mode := range []consts.ServerMode{consts.Production, consts.Test} {
		t.Run(string(mode), func(t *testing.T) {
			testCfg, controlDB, site := testutils.NewControlDBWithSite(t)
			cfg := *testCfg
			cfg.Mode = mode
			q, ctx, siteID := controlDB.Queries, t.Context(), site.SiteDB.Subdomain
			virtual := consts.ConnectorTypeVirtual
			require.NoError(t, q.CreateConnector(ctx, controldb.CreateConnectorParams{SiteID: siteID, Type: virtual,
				UrlOrUsernameEnc: new("virtual"), PasswordEnc: new("virtual"), Enabled: true}))

			require.NoError(t, connectors.SetupConnectorJobManager(&cfg, controlDB).RunConnector(ctx, connectors.ConnectorJobParams{SiteID: siteID, Type: virtual}))
			source, err := q.GetConnector(ctx, controldb.GetConnectorParams{SiteID: siteID, Type: virtual})
			require.NoError(t, err)
			require.Equal(t, mode != consts.Production, source.FirstSuccessfulSyncTime != nil)
		})
	}
}
