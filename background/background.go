package background

import (
	"context"
	"log/slog"
	"time"

	"nighttroop.t1d.nz/background/backup_sites"
	"nighttroop.t1d.nz/background/check_alarms"
	"nighttroop.t1d.nz/background/check_resources"
	"nighttroop.t1d.nz/background/connectors"
	"nighttroop.t1d.nz/background/cron"
	"nighttroop.t1d.nz/background/run_workflows"
	"nighttroop.t1d.nz/background/trim_logs"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/push"
	"nighttroop.t1d.nz/utils/s3utils"
)

type BackGroundManager struct {
	db   *db.ControlDB
	cron *cron.ACron

	BackupSiteJobManager *backup_sites.BackupSiteJobManager

	// checker checks the alarms, and stopChanges stops its checks of changes, which are done once changesDone closes
	checker     *check_alarms.Checker
	stopChanges context.CancelFunc
	changesDone chan struct{}

	// checkResources checks the server's resources at once, for RunAllNow
	checkResources func(ctx context.Context) error
}

func NewBackGroundManager(controlDB *db.ControlDB, config *config.ServerConfig, s3c *s3utils.S3Client) *BackGroundManager {
	cron := cron.NewCron(controlDB.Workflows)

	backupSiteJobManager := backup_sites.SetupBackupSiteJob(controlDB, config, s3c)
	connectorJobManager := connectors.SetupConnectorJobManager(config, controlDB)

	// The site workflow's delete forgets the tokens kept in memory of the push credentials it deletes
	controlDB.SiteEffects.Forget = push.Forget
	// Record each site written to by a model change, such as a connector's sync, for the site backup job
	controlDB.RecordModelWrites(config.Events)
	// The site job, a workflow of each minute: packages the sites written, and backs them up
	controlDB.BackupSites = backupSiteJobManager.Run

	// Sum the requests refused before they signed in
	trim_logs.SetupCron(cron)

	// Check each identity's alarms on new readings, and periodically
	checker := check_alarms.SetupCron(cron, config, controlDB)
	// Step the workflows that are due, and send their effects
	run_workflows.SetupCron(cron, controlDB)

	// Watch the server's CPU, memory and disk, warning the control site when one gets high
	checkResources := check_resources.SetupCron(cron, config, controlDB)

	// Each connector that is on has a sync workflow, which the workflow runner syncs, and a Nightscout entry that is
	// due syncs its connector
	connectorJobManager.SetupCron(cron)

	return &BackGroundManager{
		db:                   controlDB,
		cron:                 cron,
		BackupSiteJobManager: backupSiteJobManager,
		checker:              checker,
		checkResources:       checkResources,
	}
}

func (b *BackGroundManager) Start() {
	b.cron.Start()
	// A new reading or device status is checked at once, not with the cron
	if b.checker != nil {
		ctx, stop := context.WithCancel(context.Background())
		b.stopChanges, b.changesDone = stop, make(chan struct{})
		go func() {
			defer close(b.changesDone)
			b.checker.CheckChanges(ctx)
		}()
	}
	b.db.JobsRunning.Store(true)
}

// RunAllNow runs every cron job once, and each job that is a workflow of a schedule, and returns when they are done. Tests call it after each request so background
// work, like syncing, is visible straight away. It also checks the server's resources, as one run of that job only
// samples the CPU.
func (b *BackGroundManager) RunAllNow(ctx context.Context) {
	b.db.WorkflowRunner.ScheduleNow()
	for _, entry := range b.cron.Entries() {
		entry.Job.Run()
	}
	if b.checkResources == nil {
		return
	}
	if err := b.checkResources(ctx); err != nil {
		slog.ErrorContext(ctx, "Checking the server's resources", "error", err)
	}
}

// stopCronTimeout is the longest Stop waits for running cron jobs, so a stuck one cannot hang shutdown
const stopCronTimeout = time.Minute

// Stop stops the cron, waiting for its running jobs, so a backup running now does not overlap
// the final one or the DBs closing. Then it waits for the alarm pushes being sent, which started while the jobs ran,
// so they are sent and recorded before the DBs close: at most check_alarms.StopTimeout, if a push service hangs.
func (b *BackGroundManager) Stop() {
	b.db.JobsRunning.Store(false)
	select {
	case <-b.cron.Stop().Done():
	case <-time.After(stopCronTimeout):
		slog.Error("Stopping background jobs: cron jobs are still running", "timeout", stopCronTimeout)
	}

	// A workflow's effect that went on after its run is kept as sent if it ends in the time a cron job has, as a run
	// of the site job, so it does not overlap the final backup or the DBs closing
	if !b.db.WorkflowRunner.Wait(stopCronTimeout) {
		slog.Error("Stopping background jobs: effects of workflows are still being sent", "timeout", stopCronTimeout)
	}

	if b.stopChanges != nil {
		b.stopChanges()
		<-b.changesDone
	}
	if b.checker != nil {
		b.checker.StopPushRetries()
	}

	if b.checker != nil {
		b.checker.Stop(check_alarms.StopTimeout)
	}
}
