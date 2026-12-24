package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/s3utils"
	"nighttroop.t1d.nz/utils/sitelife"
)

// The site workflow (utils/sitelife) is one change of a site's state: disable, enable, archive, restore or delete. Its
// effects here write the site's row, which each query reads, and its files. MoveSite is how a request or a job changes
// a site.

// SiteEffects are what the site workflow's effects use that the server or a test sets: an upload and a download in
// place of S3's, and the forget of a deleted push credential's tokens (push.Forget, which this package cannot import)
type SiteEffects struct {
	// Upload and Download are S3's when nil, and an archive or a restore that needs S3 is refused without it
	Upload   s3utils.UploadFunc
	Download s3utils.DownloadFunc
	Forget   func(credentialID int64)
}

// ErrSiteNotMoved is a change a site's state does not have, as an enable of a site that is not disabled, or a change
// asked for while another change of the site is not done
var ErrSiteNotMoved = errors.New("site: its state has no such move")

// addSiteWorkflow adds the site workflow to the runner, with its effects
func (db *ControlDB) addSiteWorkflow() error {
	m, err := sitelife.Machine()
	if err != nil {
		return err
	}
	db.siteMachine = m
	// An archive or a restore has the time S3 gives a transfer (30 minutes), and time to write what it moved
	defer db.WorkflowRunner.SetSendTimeout(KindOf(m), 35*time.Minute)
	err = db.WorkflowRunner.Add(KindOf(m), map[string]SendEffect{
		"disable": db.siteEffect(func(ctx context.Context, id string) (int64, error) {
			res, err := db.Queries.DisableSite(ctx, controldb.DisableSiteParams{ID: id})
			return rowsOf(res, err)
		}, "disable"),
		"enable": db.siteEffect(func(ctx context.Context, id string) (int64, error) {
			res, err := db.Queries.EnableSite(ctx, controldb.EnableSiteParams{ID: id})
			return rowsOf(res, err)
		}, "enable"),
		"archive": db.siteEffect(func(ctx context.Context, id string) (int64, error) {
			upload := db.SiteEffects.Upload
			if upload == nil && db.ServerConfig.Status.S3Working {
				upload = s3utils.NewS3Client(db.ServerConfig).UploadFilesToS3
			} else if upload == nil {
				return 0, fmt.Errorf("site %s cannot be archived without S3", id)
			}
			return 1, db.ArchiveSite(ctx, id, upload)
		}, "archive"),
		"restore": db.siteEffect(func(ctx context.Context, id string) (int64, error) {
			download := db.SiteEffects.Download
			if download == nil && db.ServerConfig.Status.S3Working {
				download = s3utils.NewS3Client(db.ServerConfig).DownloadFilesFromS3
			}
			return 1, db.HydrateSite(ctx, id, download)
		}, "restore"),
		"delete": db.siteEffect(func(ctx context.Context, id string) (int64, error) {
			credentials, err := db.DeleteSites(ctx, []string{id})
			for _, credential := range credentials {
				if db.SiteEffects.Forget != nil {
					db.SiteEffects.Forget(credential)
				}
			}
			return int64(len(credentials)), err
		}, "delete"),
	})
	if err != nil {
		return err
	}
	db.WorkflowRunner.OnMoved(KindOf(m), db.logSiteMoves)
	return nil
}

// logSiteMoves is the site workflow's OnMoved: it logs each change of the site once it is done, with who asked for it,
// and, for an archive or a restore, how long it took
func (db *ControlDB) logSiteMoves(ctx context.Context, moved WorkflowMoved) {
	var site sitelife.Site
	moves := moved.Record.Moves
	if len(moves) == 0 || moves[len(moves)-1].To != "done" || json.Unmarshal(moved.Context, &site) != nil {
		return
	}
	siteID, since := moved.Of.SiteID, time.UnixMilli(site.Since)
	switch moved.Record.Input.Event {
	case "disable":
		db.Logs.SiteDisabledEvent(ctx, siteID, site.By)
	case "enable":
		db.Logs.SiteEnabledEvent(ctx, siteID, site.By)
	case "archived":
		db.Logs.SiteArchivedEvent(ctx, siteID, site.By, since)
	case "restored":
		db.Logs.SiteHydratedEvent(ctx, siteID, site.By, since)
	case "deleted":
		db.Logs.SiteDeletedEvent(ctx, siteID, "unused")
	}
}

// siteEffect is the effect of a move of sitelife.States: it does nothing to a site whose row is already in the state
// the move makes, as an effect sent again after a stop, and is an error if it moved no row
func (db *ControlDB) siteEffect(do func(ctx context.Context, id string) (int64, error), move string) SendEffect {
	makes := sitelife.States.Moves[move].To
	return func(ctx context.Context, e WorkflowEffect) (any, error) {
		row, err := db.Queries.GetSiteInAnyState(ctx, controldb.GetSiteInAnyStateParams{ID: e.Of.SiteID})
		if err != nil {
			return nil, err
		} else if row.State == makes {
			return nil, nil
		}
		if rows, err := do(ctx, e.Of.SiteID); err != nil {
			return nil, err
		} else if rows == 0 && makes != "deleted" {
			return nil, fmt.Errorf("site %s is %s, so it cannot be made %s", e.Of.SiteID, row.State, makes)
		}
		return nil, nil
	}
}

func rowsOf(res interface{ RowsAffected() (int64, error) }, err error) (int64, error) {
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// MoveSite starts a workflow of a change of a site, with the state of its row, who asked, and the change as its event,
// and runs it, so its effects are done when it returns. It is the effect's error, or ErrSiteNotMoved if the site's
// state has no such change, or another change of the site is not done.
func (db *ControlDB) MoveSite(ctx context.Context, siteID, event, by string) error {
	// The workflow's start moves by each event to a state that makes a move of the site's state machine
	d := db.siteMachine.Definition
	state, ok := d.States[d.Start].On[event]
	if !ok || !d.StartedBy(event) {
		return fmt.Errorf("site: no change %q", event)
	}
	move := d.States[state].Move
	row, err := db.Queries.GetSiteInAnyState(ctx, controldb.GetSiteInAnyStateParams{ID: siteID})
	if err != nil {
		return err
	} else if err := sitelife.States.Can(row.State, move); err != nil {
		return fmt.Errorf("%w: %w", ErrSiteNotMoved, err)
	}
	now, id := time.Now().UnixMilli(), ""
	err = writeWorkflows(ctx, db.Workflows, func(q *workflowdb.Queries) (err error) {
		if id, err = startWorkflow(ctx, q, db.siteMachine, WorkflowOf{SiteID: siteID}, sitelife.Site{State: row.State}, now); err != nil {
			return err
		}
		return addEvent(ctx, q, id, event, sitelife.Event(by), now)
	})
	if errors.Is(err, ErrWorkflowOpen) {
		return fmt.Errorf("%w: another change of site %s is not done", ErrSiteNotMoved, siteID)
	} else if err != nil {
		return err
	}
	if err := db.WorkflowRunner.RunWorkflow(ctx, id, now); err != nil {
		return err
	}
	after, err := db.Workflows.Queries.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: id})
	if err != nil {
		return err
	} else if after.State == "refused" {
		return ErrSiteNotMoved
	}
	return nil
}
