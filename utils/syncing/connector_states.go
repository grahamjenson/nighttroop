package syncing

import (
	_ "embed"

	"github.com/grahamjenson/nighttroop/modules/statemachine"
)

//go:embed connector_states.yaml
var connectorStatesYML []byte

// Connectors are the states of a site's connector and the moves between them (connector_states.yaml). Code that asks
// if a connector syncs, or if a failed sync turns it off, asks Connectors, not its row's columns.
var Connectors = statemachine.MustLoad(connectorStatesYML)

// ConnectorState is the state of a connector from its row: its URL or username, encrypted, whether it is on, when a
// sync first worked with its details, and whether it keeps the errors of a failed sync (previous_sync_errors). A
// connector that needs no details, as a virtual one, has none while on.
func ConnectorState(details *string, enabled bool, firstSyncAt *int64, syncErrors bool) string {
	switch {
	case !enabled && syncErrors:
		return "stopped"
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

// Health is how a connector's syncs go, as each connector page shows it
type Health string

const (
	// HealthStopped is a connector in the state stopped: its first sync failed, so it turned itself off
	HealthStopped Health = "stopped"
	// HealthOff is a connector that does not sync, as its person turned it off or removed it
	HealthOff Health = "off"
	// HealthFailing is a connector that syncs, whose last sync failed
	HealthFailing Health = "failing"
	// HealthWaiting is a connector that syncs, and no sync of it worked yet
	HealthWaiting Health = "waiting"
	// HealthWorking is a connector that syncs, whose last sync worked
	HealthWorking Health = "working"
)

// HealthOf is how a connector's syncs go from its row: whether it is on, whether it keeps the errors of a failed sync,
// its failed syncs in a row, and whether a sync of it ever worked. A connector that does not sync is stopped or off,
// as its state says. The failed syncs in a row stay as they were when the person turns it off, so they do not say why
// it is off.
func HealthOf(enabled, syncErrors bool, failedInARow int64, everWorked bool) Health {
	switch {
	case !enabled && syncErrors:
		return HealthStopped
	case !enabled:
		return HealthOff
	case failedInARow > 0:
		return HealthFailing
	case !everWorked:
		return HealthWaiting
	}
	return HealthWorking
}
