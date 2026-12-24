package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/jobsdb"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/jobs"
	"nighttroop.t1d.nz/utils/metrics"
	"nighttroop.t1d.nz/utils/workflow"
)

// The workflows of the server's jobs (utils/jobs): the runner starts each one by the schedule of its YAML, and sends
// its run, which is the work of the job

// addJobWorkflows adds each job's workflow to the runner, with its run
func (db *ControlDB) addJobWorkflows(config *config.ServerConfig) error {
	return errors.Join(db.addDeleteExpiredNoticesJob(), db.addTrimWorkflowsJob(), db.addTrimLogsJob(config), db.addMeasureSitesJob(),
		db.addSummariseJobsJob(config), db.addBackupSitesJob())
}

// addJob adds a job's workflow to the runner, with the sender of its run
func (db *ControlDB) addJob(load func() (*workflow.Machine[jobs.Job], error), send map[string]SendEffect) error {
	m, err := load()
	if err != nil {
		return err
	}
	return db.WorkflowRunner.Add(KindOf(m), send)
}

// addSummariseJobsJob adds the job that summarises the runs of the cron jobs that ended more than a minute ago. In
// tests it summarises each run that ended, so they see the stats at once.
func (db *ControlDB) addSummariseJobsJob(config *config.ServerConfig) error {
	return db.addJob(jobs.SummariseJobsMachine, map[string]SendEffect{"run": func(ctx context.Context, _ WorkflowEffect) (any, error) {
		after := int64(60)
		if config.IsTest() {
			after = 0
		}
		return nil, errors.Join(db.Jobs.BuildDailyReports(ctx, after), db.SummariseWorkflows(ctx, time.Now()))
	}})
}

// backupSitesTimeout is how long a run of the site job has, as it copies many sites to S3
const backupSitesTimeout = 30 * time.Minute

// addBackupSitesJob adds the site job, whose run the server gives (BackupSites). A server with no background jobs, as
// in a test, gives none: then the job does nothing.
func (db *ControlDB) addBackupSitesJob() error {
	defer func() {
		if m, err := jobs.BackupSitesMachine(); err == nil {
			db.WorkflowRunner.SetSendTimeout(KindOf(m), backupSitesTimeout)
		}
	}()
	return db.addJob(jobs.BackupSitesMachine, map[string]SendEffect{"run": func(ctx context.Context, _ WorkflowEffect) (any, error) {
		if db.BackupSites == nil {
			return nil, nil
		}
		return nil, db.BackupSites(ctx)
	}})
}

// ScheduledWorkflowHours is how long a workflow that a schedule started is kept after it ended (TrimWorkflows)
const ScheduledWorkflowHours = 72

// WorkflowStatsQueue is the queue of the daily stats of the workflows, as cron is that of the cron jobs
const WorkflowStatsQueue = "workflow"

// SummariseWorkflows keeps the daily stats of the workflows in the jobs DB, with those of the cron jobs, so the Job
// Stats page and reports read both: for each kind, and each day (UTC) that a workflow of it ended in, how many ended,
// how many of them in the state failed, and how long they were open. It counts yesterday and today again at each run,
// which is before a workflow of those days is deleted, so a run that is repeated or missed changes nothing.
func (db *ControlDB) SummariseWorkflows(ctx context.Context, now time.Time) error {
	from := now.UTC().Truncate(24*time.Hour).AddDate(0, 0, -1)
	stats, err := db.Workflows.Queries.WorkflowStatsOfDays(ctx, workflowdb.WorkflowStatsOfDaysParams{From: from.UnixMilli()})
	if err != nil {
		return fmt.Errorf("the workflows were not counted: %w", err)
	}
	for _, s := range stats {
		if err := db.Jobs.Queries.SetJobStatsDaily(ctx, jobsdb.SetJobStatsDailyParams{DayQueueJob: s.Day + "::" + WorkflowStatsQueue + "::" + s.Kind,
			TotalJobs: s.Total, TotalSuccess: s.Total - s.Failed, TotalFailed: s.Failed, DurationSum: s.DurationSum,
			DurationSquaredSum: s.DurationSquaredSum}); err != nil {
			return fmt.Errorf("the stats of workflow %s of %s were not kept: %w", s.Kind, s.Day, err)
		}
	}
	return nil
}

// addMeasureSitesJob adds the job that measures the sites
func (db *ControlDB) addMeasureSitesJob() error {
	return db.addJob(jobs.MeasureSitesMachine, map[string]SendEffect{"run": func(ctx context.Context, _ WorkflowEffect) (any, error) {
		return nil, db.MeasureSites(ctx)
	}})
}

// MeasureSites keeps each site DB's size and the size of each of its tables, and scores each site for abuse, and
// measures the tables of the server's own DBs too. Each site's DB, and its tables, are measured here, as its syncs write to it
// without a request that would measure it, and measuring tables reads a whole DB, too slow for a page or a check every
// 30 seconds.
func (db *ControlDB) MeasureSites(ctx context.Context) error {
	sites := db.AllSites()
	var bytes float64
	for _, site := range sites {
		if kb := site.EstimatedSizeKB(); kb != nil {
			bytes += float64(*kb) * 1024
		}
	}
	metrics.SiteDBs(bytes)
	return errors.Join(db.RecordSiteSizes(ctx, sites), db.RecordAbuseScores(ctx, sites), db.RecordSiteTableSizes(ctx, sites), db.RecordServerTableSizes(ctx))
}

func (db *ControlDB) addDeleteExpiredNoticesJob() error {
	return db.addJob(jobs.DeleteExpiredNoticesMachine, map[string]SendEffect{"run": db.deleteExpiredNotices})
}

// addTrimWorkflowsJob adds the job that deletes the old workflows (TrimWorkflows), and its run is how many rows
func (db *ControlDB) addTrimWorkflowsJob() error {
	return db.addJob(jobs.TrimWorkflowsMachine, map[string]SendEffect{"run": func(ctx context.Context, _ WorkflowEffect) (any, error) {
		deleted, err := db.TrimWorkflows(ctx, time.Now())
		return map[string]int64{"deleted": deleted}, err
	}})
}

// addTrimLogsJob adds the job that trims the logs DB to the rows and the days of the config, as they are at each run
func (db *ControlDB) addTrimLogsJob(config *config.ServerConfig) error {
	return db.addJob(jobs.TrimLogsMachine, map[string]SendEffect{"run": func(ctx context.Context, _ WorkflowEffect) (any, error) {
		return nil, db.Logs.Trim(ctx, int64(config.LogsDBMaxRowsPerTable), time.Now().AddDate(0, 0, -config.LogsDBMaxDays))
	}})
}

// deleteExpiredNotices deletes the notices past the time they expire at, and is how many
func (db *ControlDB) deleteExpiredNotices(ctx context.Context, _ WorkflowEffect) (any, error) {
	deleted, err := db.Queries.DeleteExpiredNotices(ctx, controldb.DeleteExpiredNoticesParams{Now: time.Now().UnixMilli()})
	if err != nil {
		return nil, fmt.Errorf("the expired notices were not deleted: %w", err)
	}
	return map[string]int64{"deleted": deleted}, nil
}
