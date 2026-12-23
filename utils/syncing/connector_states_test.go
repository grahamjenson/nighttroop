package syncing_test

import (
	"os"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/utils/syncing"
)

// A connector's state is from its row: stopped when off and it keeps a failed sync's errors, removed when off with no
// details, off, new until a sync works with its details, then synced. It syncs while new or synced, and a failed sync
// stops it only while new.
func TestAConnectorsState(t *testing.T) {
	details, at := new("enc"), new(int64(1))
	assert.Equal(t, "removed", syncing.ConnectorState(nil, false, nil, false))
	assert.Equal(t, syncing.Connectors.Start, syncing.ConnectorState(nil, false, nil, false), "a site starts with no connector")
	assert.Equal(t, "off", syncing.ConnectorState(details, false, at, false))
	assert.Equal(t, "stopped", syncing.ConnectorState(details, false, nil, true))
	assert.Equal(t, "stopped", syncing.ConnectorState(nil, false, nil, true), "a virtual connector stops too")
	assert.Equal(t, "new", syncing.ConnectorState(details, true, nil, true), "a connector on that failed is not stopped")
	assert.Equal(t, "new", syncing.ConnectorState(nil, true, nil, false), "a virtual connector has no details")
	assert.Equal(t, "synced", syncing.ConnectorState(details, true, at, false))
	for state, syncs := range map[string]bool{"removed": false, "off": false, "stopped": false, "new": true, "synced": true} {
		assert.Equal(t, syncs, syncing.Connectors.Has(state, "syncs"), state)
		assert.Equal(t, state == "new", syncing.Connectors.Has(state, "stops_when_a_sync_fails"), state)
	}
	assert.Equal(t, "stopped", must(syncing.Connectors.Move("new", "stop")))
	assert.Error(t, syncing.Connectors.Can("synced", "stop"))
	assert.Equal(t, "off", must(syncing.Connectors.Move("stopped", "turn_off")), "a save off clears the errors")
}

// How a connector's syncs go agrees with its state: stopped in the state stopped, off in each other state that does
// not sync, and else failing, waiting or working by its counts
func TestAConnectorsHealth(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		for _, syncErrors := range []bool{false, true} {
			state := syncing.ConnectorState(new("enc"), enabled, nil, syncErrors)
			health := syncing.HealthOf(enabled, syncErrors, 0, true)
			assert.Equal(t, state == "stopped", health == syncing.HealthStopped, state)
			assert.Equal(t, !syncing.Connectors.Has(state, "syncs") && state != "stopped", health == syncing.HealthOff, state)
		}
	}
	assert.Equal(t, syncing.HealthFailing, syncing.HealthOf(true, true, 2, true))
	assert.Equal(t, syncing.HealthWaiting, syncing.HealthOf(true, false, 0, false))
	assert.Equal(t, syncing.HealthWorking, syncing.HealthOf(true, false, 0, true))
	assert.Equal(t, syncing.HealthOff, syncing.HealthOf(false, false, 3, true), "a person turned off a connector that failed")
}

func must(state string, err error) string {
	if err != nil {
		panic(err)
	}
	return state
}

// Each query that changes the state of a connector's row makes one of its moves: a save forgets the first sync and the
// errors (save, turn_off), a remove deletes the details and the errors and turns it off (remove), the first sync that works keeps its time (sync),
// and a failed sync turns it off only when its workflow asks (stop)
func TestTheConnectorQueriesAreItsMoves(t *testing.T) {
	queries, err := os.ReadFile("../../data/sql/controldb/queries/site_connectors.sql")
	require.NoError(t, err)
	query := func(name string) string {
		found := regexp.MustCompile(`(?s)-- name: ` + name + ` [^;]*;`).Find(queries)
		require.NotNil(t, found, name)
		return string(found)
	}
	assert.Regexp(t, `first_successful_sync_time = NULL,\s*previous_sync_errors = NULL`, query("UpdateConnector"), "a save leaves stopped")
	assert.Regexp(t, `enabled = 0,[^;]*url_or_username_enc = NULL,[^;]*previous_sync_errors = NULL,[^;]*first_successful_sync_time = NULL`, query("DeleteConnector"))
	assert.Contains(t, query("UpdateConnectorReportsSuccess"), "first_successful_sync_time = COALESCE(first_successful_sync_time,")
	assert.Contains(t, query("UpdateConnectorReportsFailure"), "enabled = CASE WHEN CAST(sqlc.arg('TurnOff') AS BOOLEAN) THEN 0 ELSE enabled END")
	assert.NotContains(t, query("UpdateConnectorReportsFailure"), "first_successful_sync_time")
	assert.Contains(t, query("GetEnabledConnectors"), "WHERE enabled = 1", "the connectors that sync are the new and synced ones")
}
