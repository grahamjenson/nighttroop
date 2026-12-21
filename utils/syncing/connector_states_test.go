package syncing_test

import (
	"os"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/utils/syncing"
)

// A connector's state is from its row: removed when off with no details, off, new until a sync works with its details, then
// synced. It syncs while new or synced, and a failed sync turns it off only while new.
func TestAConnectorsState(t *testing.T) {
	details, at := new("enc"), new(int64(1))
	assert.Equal(t, "removed", syncing.ConnectorState(nil, false, nil))
	assert.Equal(t, "off", syncing.ConnectorState(details, false, at))
	assert.Equal(t, "new", syncing.ConnectorState(details, true, nil))
	assert.Equal(t, "new", syncing.ConnectorState(nil, true, nil), "a virtual connector has no details")
	assert.Equal(t, "synced", syncing.ConnectorState(details, true, at))
	for state, syncs := range map[string]bool{"removed": false, "off": false, "new": true, "synced": true} {
		assert.Equal(t, syncs, syncing.Connectors.Has(state, "syncs"), state)
		assert.Equal(t, state == "new", syncing.Connectors.Has(state, "stops_when_a_sync_fails"), state)
	}
	assert.NoError(t, syncing.Connectors.Can("new", "stop"))
	assert.Error(t, syncing.Connectors.Can("synced", "stop"))
}

// Each query that changes the state of a connector's row makes one of its moves: a save forgets the first sync (save,
// turn_off), a remove deletes the details and turns it off (remove), the first sync that works keeps its time (sync),
// and a failed sync turns it off only when its workflow asks (stop)
func TestTheConnectorQueriesAreItsMoves(t *testing.T) {
	queries, err := os.ReadFile("../../data/sql/controldb/queries/site_connectors.sql")
	require.NoError(t, err)
	query := func(name string) string {
		found := regexp.MustCompile(`(?s)-- name: ` + name + ` [^;]*;`).Find(queries)
		require.NotNil(t, found, name)
		return string(found)
	}
	assert.Contains(t, query("UpdateConnector"), "first_successful_sync_time = NULL")
	assert.Regexp(t, `enabled = 0,[^;]*url_or_username_enc = NULL,[^;]*first_successful_sync_time = NULL`, query("DeleteConnector"))
	assert.Contains(t, query("UpdateConnectorReportsSuccess"), "first_successful_sync_time = COALESCE(first_successful_sync_time,")
	assert.Contains(t, query("UpdateConnectorReportsFailure"), "enabled = CASE WHEN CAST(sqlc.arg('TurnOff') AS BOOLEAN) THEN 0 ELSE enabled END")
	assert.NotContains(t, query("UpdateConnectorReportsFailure"), "first_successful_sync_time")
	assert.Contains(t, query("GetEnabledConnectors"), "WHERE enabled = 1", "the connectors that sync are the new and synced ones")
}
