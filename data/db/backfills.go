package db

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/backfilling"
	"nighttroop.t1d.nz/utils/consts"
)

// The backfill workflow (utils/backfilling) runs one backfill of a site's connector. Its open workflow, of the site
// with the connector's type as its subject, is what lets a connector have one backfill at a time.

// ConnectorEffects are what the backfill and connector sync workflows' effects use that the connector jobs set:
// Backfill fetches the records of the effect's range (a backfilling.Range), and Sync syncs the connector as the
// effect's syncing.Ask says, and is its syncing.Result. Each keeps how it went on the connector's row. With none, as
// in a test with no connector jobs, a backfill or sync fails.
type ConnectorEffects struct {
	Backfill SendEffect
	Sync     SendEffect
}

// ErrBackfillRunning is a backfill asked for while the connector has one open
var ErrBackfillRunning = errors.New("a backfill is already running")

// backfillTimeout is how long the runner gives a backfill: the backfill stops itself before then
// (background/connectors), and then writes how it went
const backfillTimeout = 2 * time.Minute

// addBackfillWorkflow adds the backfill workflow to the runner, with its effect
func (db *ControlDB) addBackfillWorkflow() error {
	m, err := backfilling.Machine()
	if err != nil {
		return err
	}
	db.backfillMachine = m
	defer db.WorkflowRunner.SetSendTimeout(KindOf(m), backfillTimeout)
	return db.WorkflowRunner.Add(KindOf(m), map[string]SendEffect{
		"backfill": func(ctx context.Context, e WorkflowEffect) (any, error) {
			if db.ConnectorEffects.Backfill == nil {
				return nil, &EffectError{Permanent: true, Err: errors.New("no connector jobs send backfills")}
			}
			return db.ConnectorEffects.Backfill(ctx, e)
		},
	})
}

// StartBackfill starts a backfill of a site's connector of the range, which the workflow runner sends, and keeps its
// range on the connector's row. It is ErrBackfillRunning, and starts nothing, if the connector has a backfill open, so
// a double click starts only one.
func (db *ControlDB) StartBackfill(ctx context.Context, siteID string, connectorType consts.ConnectorType, r backfilling.Range) error {
	_, err := StartWorkflow(ctx, db.Workflows, db.backfillMachine, WorkflowOf{SiteID: siteID, Subject: string(connectorType)}, r, time.Now().UnixMilli())
	if errors.Is(err, ErrWorkflowOpen) {
		return ErrBackfillRunning
	} else if err != nil {
		return err
	}
	// The backfill started, so a row that is not kept only shows less on the page
	if err := db.Queries.StartConnectorBackfill(ctx, controldb.StartConnectorBackfillParams{From: &r.From, To: &r.To, Type: connectorType, SiteID: siteID}); err != nil {
		slog.ErrorContext(ctx, "A backfill started, but its range is not on its connector", "error", err)
	}
	return nil
}
