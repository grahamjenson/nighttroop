package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"

	"nighttroop.t1d.nz/data/replica"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/livedb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils"
	"nighttroop.t1d.nz/utils/alarms/alarming"
	"nighttroop.t1d.nz/utils/aslog"
	"nighttroop.t1d.nz/utils/backfilling"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/emaillink"
	"nighttroop.t1d.nz/utils/security"
	"nighttroop.t1d.nz/utils/sitelife"
	"nighttroop.t1d.nz/utils/syncing"
	"nighttroop.t1d.nz/utils/workflow"
)

type ControlDB struct {
	*controldb.DB

	sites openSites
	// createSiteLock serialises CreateSite and HydrateSite so two calls never pick, open or delete the same subdomain's DB
	createSiteLock sync.Mutex
	// keySetsLock makes one promote of a generation of keys, or one batch of a move of the stored secrets to the
	// primary, at a time, see PromoteKeySet and MigrateSecrets
	keySetsLock sync.Mutex
	// KeyMigration is the last move of the stored secrets to the primary generation since the start, see MigrateSecrets
	KeyMigration atomic.Pointer[security.KeyMigration]

	Logs *LogsDB
	// Workflows are each site's workflows (utils/workflow): their state and context, records, events and effects, which
	// include each identity's alarms (alarms.go). It is not backed up, as a record is kept only 90 days and an alarm is
	// remade by the next check (docs/alarms.md).
	Workflows *workflowdb.DB
	// WorkflowRunner steps the workflows of each kind added to it, and sends their effects (workflow_runner.go)
	WorkflowRunner *WorkflowRunner
	// BackupSites is the run of the site job (the workflow backup_sites), which the background manager gives before
	// the jobs start (job_workflows.go)
	BackupSites func(context.Context) error
	// SiteEffects are what the site workflow's effects use that the server or a test sets (site_workflow.go)
	SiteEffects SiteEffects
	siteMachine *workflow.Machine[sitelife.Site]
	// AlarmEffects are the senders of the alarming workflow's effects that the alarm checker sets (alarms.go)
	AlarmEffects    AlarmEffects
	alarmingMachine *workflow.Machine[alarming.Alarming]
	// ConnectorEffects are the senders of the backfill and connector sync workflows' effects that the connector jobs
	// set (backfills.go, connector_syncs.go)
	ConnectorEffects     ConnectorEffects
	backfillMachine      *workflow.Machine[backfilling.Range]
	emailLinkMachine     *workflow.Machine[emaillink.Link]
	connectorSyncMachine *workflow.Machine[syncing.Sync]
	// Live is what the server keeps only while it runs, like each identity's alarms
	Live *livedb.DB

	setup setup
	// unavailable are the live and disabled sites whose DB is not open, as it was missing or did not open at start
	unavailable unavailableSites
	// recordsKept are how many records the workflows of each site keep, as last read (workflow_records.go)
	recordsKept recordsKept
	// measured are the server's own DBs' tables as last measured, by DB name, to *measuredTables, kept in memory as those
	// DBs have no row of their own to keep them in
	measured sync.Map
	// replica replicates the control DB once Replicate starts it. Nil, as without S3 or in tests, replicates nothing.
	replica *replica.Replica
	// diskFull is whether the DBs' disk had less than DiskRefuseFreeMB free at the last check of the server's resources
	diskFull atomic.Bool
	// JobsRunning is whether the background jobs are started and not stopped, for the readiness check
	JobsRunning atomic.Bool
}

// DiskFull is whether the DBs' disk was nearly full at the last check, so sites are not created and their writes that
// add data are refused, as a full disk would stop every site
func (db *ControlDB) DiskFull() bool { return db.diskFull.Load() }

// SetDiskFull keeps whether the DBs' disk is nearly full, and is whether that changed
func (db *ControlDB) SetDiskFull(full bool) bool { return db.diskFull.Swap(full) != full }

// Replicate replicates the control DB to S3 with control, as it is written. The replica is made with the primary
// generation of keys: when Start moved it there, with its first snapshot in S3, that generation is recorded as the
// replica generation. A server that stops before the record does the move again at its next start.
func (db *ControlDB) Replicate(ctx context.Context, control *replica.Replica) error {
	if err := control.Start(ctx, db.Path); err != nil {
		return err
	}
	if err := db.recordReplicaKeySet(ctx, control.Generation()); err != nil {
		control.Abandon()
		return err
	}
	db.replica = control
	return nil
}

func NewControlDB(ctx context.Context, serverConfig *config.ServerConfig) (*ControlDB, error) {

	rawDB, err := controldb.NewDB(ctx, serverConfig)
	if err != nil {
		return nil, fmt.Errorf("cannot open control db: %w", err)
	}

	logs, err := NewLogsDB(ctx, serverConfig)
	if err != nil {
		return nil, err
	}

	// The jobs DB is no more: the runs of the cron jobs and the daily stats are tables of the workflow DB
	if err := removeDB(serverConfig.DBDir() + "/jobsdb.sqlite"); err != nil {
		return nil, fmt.Errorf("cannot remove the old jobs db: %w", err)
	}
	workflows, err := openDisposable(ctx, workflowdb.GetPath(serverConfig), func() (*workflowdb.DB, error) { return workflowdb.NewDB(ctx, serverConfig) })
	if err != nil {
		return nil, fmt.Errorf("cannot open workflow db: %w", err)
	}

	// Staging starts with no workflows, so a workflow changed in place needs no new version for the workflows before
	// it. It keeps the runs of the cron jobs and the daily stats, which are tables of the same DB.
	if serverConfig.IsStaging() {
		if err := workflows.Queries.DeleteAllWorkflows(ctx); err != nil {
			return nil, fmt.Errorf("cannot delete the workflows of staging: %w", err)
		}
	}

	live, err := livedb.NewDB(ctx, serverConfig)
	if err != nil {
		return nil, fmt.Errorf("cannot open live db: %w", err)
	}

	controlDB := &ControlDB{
		DB:        rawDB,
		Logs:      logs,
		Workflows: workflows,
		Live:      live,
		// Each kind of workflow the server runs is added to it here
		WorkflowRunner: NewWorkflowRunner(workflows),
		sites:          openSites{bySubdomain: map[string]*SiteDB{}},
	}

	controlDB.WorkflowRunner.Clock = func() int64 { return time.Now().UnixMilli() }
	controlDB.WorkflowRunner.RecordsKept = controlDB.MaxWorkflowRecords
	if err := controlDB.addSiteWorkflow(); err != nil {
		return nil, fmt.Errorf("cannot load the site workflow: %w", err)
	}
	if err := controlDB.addAlarmingWorkflow(serverConfig.Events); err != nil {
		return nil, fmt.Errorf("cannot load the alarming workflow: %w", err)
	}
	if err := controlDB.addBackfillWorkflow(); err != nil {
		return nil, fmt.Errorf("cannot load the backfill workflow: %w", err)
	}
	if err := controlDB.addEmailLinkWorkflow(); err != nil {
		return nil, fmt.Errorf("cannot load the email link workflow: %w", err)
	}
	if err := controlDB.addJobWorkflows(serverConfig); err != nil {
		return nil, fmt.Errorf("cannot load the workflows of the jobs: %w", err)
	}
	if err := controlDB.addConnectorSyncWorkflow(serverConfig.BackgroundConnectorWorkers); err != nil {
		return nil, fmt.Errorf("cannot load the connector sync workflow: %w", err)
	}

	// Without a control admin the server starts in setup, see control_setup.go
	if err := controlDB.startSetupIfNoAdmin(ctx); err != nil {
		return nil, fmt.Errorf("cannot check for the control admin: %w", err)
	}

	// Before anything is encrypted or replicated
	if err := controlDB.LoadKeySets(ctx); err != nil {
		return nil, fmt.Errorf("cannot use the keys: %w", err)
	}

	if err := controlDB.LoadRateLimits(ctx); err != nil {
		return nil, fmt.Errorf("cannot load the rate limits: %w", err)
	}

	if err := controlDB.fillSites(ctx); err != nil {
		return nil, fmt.Errorf("cannot fill sites: %w", err)
	}

	return controlDB, nil
}

// fillSites opens every live and disabled site's DB. Opening one is mostly SQLite reading its schema, which with
// thousands of sites is most of the server's start, so a site is opened on each core at once.
func (db *ControlDB) fillSites(ctx context.Context) error {
	res, err := db.Queries.GetLiveAndDisabledSites(ctx)
	if err != nil {
		return fmt.Errorf("cannot query sites: %w", err)
	}

	slog.Info("Opening every site", "sites", len(res))
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(runtime.NumCPU())
	for _, model := range res {
		// A site without its DB, or whose DB does not open, is unavailable, so the start goes on without it, and is
		// restored from its backup by RestoreUnavailableSites
		if !utils.FileExists(sitedb.GetPath(model.ID, db.ServerConfig)) {
			slog.ErrorContext(aslog.WithSite(ctx, model.ID), "Site DB is missing, so the site is unavailable", "site_id", model.ID)
			db.MakeSiteUnavailable(model.ID, UnavailableMissing)
			continue
		}
		g.Go(func() error {
			siteDB, err := NewSiteDB(ctx, model.ID, db.ServerConfig)
			if err != nil {
				slog.ErrorContext(aslog.WithSite(ctx, model.ID), "Site DB does not open, so the site is unavailable", "site_id", model.ID, "error", err)
				db.MakeSiteUnavailableFor(model.ID, err)
				return nil
			}
			db.sites.add(siteDB)
			return nil
		})
	}
	return g.Wait()
}

func (db *ControlDB) GetNSitesDBs() int {
	return db.sites.count()
}

// CountUnavailableSites is how many live and disabled sites have no open DB
func (db *ControlDB) CountUnavailableSites() int {
	db.unavailable.mu.RLock()
	defer db.unavailable.mu.RUnlock()
	return len(db.unavailable.reasons)
}

func (db *ControlDB) AllSites() []*SiteDB {
	return db.sites.all()
}

func (db *ControlDB) SubdomainUsed(ctx context.Context, subdomain string) bool {
	exists, err := db.Queries.SiteExists(ctx, controldb.SiteExistsParams{
		ID: subdomain,
	})
	if err != nil {
		return false
	}
	return exists
}

// ErrSiteNotFound is a site there is not, or whose DB is not open, as against one that cannot be looked up now
var ErrSiteNotFound = errors.New("site not found")

func (db *ControlDB) GetSite(ctx context.Context, subdomain string) (*SiteDB, *controldb.Site, error) {
	model, err := db.Queries.GetSite(ctx, controldb.GetSiteParams{
		ID: subdomain,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, ErrSiteNotFound
	}
	if err != nil {
		return nil, nil, fmt.Errorf("Cannot get site from db: %w", err)
	}
	if model.ID == "" {
		return nil, nil, ErrSiteNotFound
	}

	siteDB := db.sites.get(subdomain)
	if siteDB == nil && db.unavailable.has(subdomain) {
		return nil, nil, ErrSiteUnavailable
	}
	if siteDB == nil {
		return nil, nil, fmt.Errorf("Cannot get SiteDB from memory: %w in memory", ErrSiteNotFound)
	}
	return siteDB, model, nil
}

// Close sends the control DB's last writes to its replica, then closes the DBs
func (db *ControlDB) Close() error {
	if err := db.replica.Close(context.Background()); err != nil {
		slog.Error("Failed to send the control DB's last writes to its replica", "error", err)
	}
	for _, site := range db.sites.all() {
		err := site.Close()
		if err != nil {
			slog.Error("Failed to close site db", "subdomain", site.Subdomain, "error", err)
		}
	}

	if err := db.Logs.Close(); err != nil {
		slog.Error("Failed to close logs db", "error", err)
	}

	if err := db.Workflows.Close(); err != nil {
		slog.Error("Failed to close workflow db", "error", err)
	}

	if err := db.Live.Close(); err != nil {
		slog.Error("Failed to close live db", "error", err)
	}

	return db.SQLiteDB.Close()
}

// GetSiteDBsFromModels is the open DB of each site, leaving out, and logging, any site not open, so one site without its
// DB does not stop the rest
func (db *ControlDB) GetSiteDBsFromModels(models []*controldb.Site) []*SiteDB {
	sites := []*SiteDB{}
	for _, model := range models {
		site := db.sites.get(model.ID)
		// An unavailable site is left out quietly, as its restore logs why
		if site == nil && !db.unavailable.has(model.ID) {
			slog.Error("Site is not open, so it is left out", "site_id", model.ID)
		}
		if site == nil {
			continue
		}
		sites = append(sites, site)
	}

	return sites
}
