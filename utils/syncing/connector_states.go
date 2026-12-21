package syncing

import (
	_ "embed"

	"nighttroop.t1d.nz/utils/statemachine"
)

//go:embed connector_states.yaml
var connectorStatesYML []byte

// Connectors are the states of a site's connector and the moves between them (connector_states.yaml). Code that asks
// if a connector syncs, or if a failed sync turns it off, asks Connectors, not its row's columns.
var Connectors = statemachine.MustLoad(connectorStatesYML)

// ConnectorState is the state of a connector from its row: its URL or username, encrypted, whether it is on, and
// when a sync first worked with its details. A connector that needs no details, as a virtual one, has none while on.
func ConnectorState(details *string, enabled bool, firstSyncAt *int64) string {
	switch {
	case !enabled && details == nil:
		return "removed"
	case !enabled:
		return "off"
	case firstSyncAt == nil:
		return "new"
	}
	return "synced"
}

// state is the state of the connector of a sync workflow, which syncs only while the connector is on
func (c *Sync) state() string {
	if c.Synced {
		return "synced"
	}
	return "new"
}
