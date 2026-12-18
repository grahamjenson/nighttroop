package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/syncing"
)

// The connector sync workflow (utils/syncing) decides when each connector of a site syncs. Its open workflow is of the
// site, with the connector's type as its subject. A person's save of the connector gives it an event, and the runner
// sends its syncs (ConnectorEffects.Sync).

// syncTimeout is how long the runner gives a sync: the sync stops itself before then (background/connectors), and
// then keeps how it went
const syncTimeout = 30 * time.Second

// addConnectorSyncWorkflow adds the connector sync workflow to the runner, with its effect, which sends at most
// syncWorkers syncs at one time
func (db *ControlDB) addConnectorSyncWorkflow(syncWorkers int) error {
	m, err := syncing.Machine()
	if err != nil {
		return err
	}
	db.connectorSyncMachine = m
	err = db.WorkflowRunner.Add(KindOf(m), map[string]SendEffect{
		"sync": func(ctx context.Context, e WorkflowEffect) (any, error) {
			if db.ConnectorEffects.Sync == nil {
				return nil, &EffectError{Permanent: true, Err: errors.New("no connector jobs send syncs")}
			}
			return db.ConnectorEffects.Sync(ctx, e)
		},
	})
	if err != nil {
		return err
	}
	db.WorkflowRunner.SetSendTimeout(KindOf(m), syncTimeout)
	db.WorkflowRunner.SetSendLimit(KindOf(m), syncWorkers)
	db.WorkflowRunner.OnMoved(KindOf(m), db.logConnectorSyncMoves)
	return nil
}

// logConnectorSyncMoves is the connector sync workflow's OnMoved: it logs that a failure turned the connector off when
// the workflow turns it off, and not when a sync that a person's save made old failed. A sync of a connector that was
// turned off already moves to turned_off too, and is not logged.
func (db *ControlDB) logConnectorSyncMoves(ctx context.Context, moved WorkflowMoved) {
	moves := moved.Record.Moves
	if len(moves) == 0 || moves[len(moves)-1].By != "off" {
		return
	}
	var r syncing.Result
	if moved.Record.Input.Event == "synced" && json.Unmarshal(moved.Record.Input.Payload, &r) == nil && r.Outcome == syncing.Off {
		return
	}
	db.Logs.ConnectorTurnedOffEvent(ctx, moved.Of.SiteID, consts.ConnectorType(moved.Of.Subject))
}

// ConnectorSaved gives a site's connector's sync workflow the save of its details, and starts one if it has none. A
// connector that is on then syncs.
func (db *ControlDB) ConnectorSaved(ctx context.Context, siteID string, connectorType consts.ConnectorType, enabled bool) error {
	payload, err := json.Marshal(syncing.Saved{Enabled: enabled})
	if err != nil {
		return err
	}
	_, err = AddWorkflowEventOrStart(ctx, db.Workflows, db.connectorSyncMachine, WorkflowOf{SiteID: siteID, Subject: string(connectorType)},
		syncing.Sync{}, "saved", payload, time.Now().UnixMilli())
	return err
}

// ConnectorRemoved ends a site's connector's sync workflow, if it has one
func (db *ControlDB) ConnectorRemoved(ctx context.Context, siteID string, connectorType consts.ConnectorType) error {
	of := WorkflowOf{SiteID: siteID, Subject: string(connectorType)}
	return AddWorkflowEventIfOpen(ctx, db.Workflows, db.connectorSyncMachine.Definition.Name, of, "removed", nil, time.Now().UnixMilli())
}

// ConnectorEntryDue syncs a site's connector that works now, as its Nightscout's next entry is due
func (db *ControlDB) ConnectorEntryDue(ctx context.Context, siteID string, connectorType consts.ConnectorType) error {
	of := WorkflowOf{SiteID: siteID, Subject: string(connectorType)}
	return AddWorkflowEventIfOpen(ctx, db.Workflows, db.connectorSyncMachine.Definition.Name, of, "entry_due", nil, time.Now().UnixMilli())
}

// StartConnectorSyncs starts a sync workflow of each connector that is on and has none open, as one saved before
// connectors synced by workflows, or whose workflow ended as it could not step. Each starts with the wait and the last
// sync its row has, so one that is failing waits out its backoff. It is how many it started.
func (db *ControlDB) StartConnectorSyncs(ctx context.Context) (int, error) {
	connectors, err := db.Queries.GetEnabledConnectors(ctx)
	if err != nil {
		return 0, err
	}
	started := 0
	for _, connector := range connectors {
		of := WorkflowOf{SiteID: connector.SiteID, Subject: string(connector.Type)}
		c := syncing.Sync{Interval: connector.SyncIntervalSeconds}
		if connector.LastAttemptedSync != nil {
			c.LastAt = *connector.LastAttemptedSync
		}
		payload, err := json.Marshal(syncing.Saved{Enabled: true, Synced: connector.FirstSuccessfulSyncTime != nil})
		if err != nil {
			return started, err
		}
		startedOne := false
		err = writeWorkflows(ctx, db.Workflows, func(q *workflowdb.Queries) error {
			_, err := q.GetOpenWorkflow(ctx, workflowdb.GetOpenWorkflowParams{Kind: db.connectorSyncMachine.Definition.Name, SiteID: of.SiteID, Subject: of.Subject})
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			now := time.Now().UnixMilli()
			id, err := startWorkflow(ctx, q, db.connectorSyncMachine, of, c, now)
			if err != nil {
				return err
			}
			startedOne = true
			return addEvent(ctx, q, id, "saved", payload, now)
		})
		if err != nil {
			return started, fmt.Errorf("cannot start the sync workflow of %s's %s connector: %w", connector.SiteID, connector.Type, err)
		} else if startedOne {
			started++
		}
	}
	return started, nil
}
