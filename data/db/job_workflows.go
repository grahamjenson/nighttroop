package db

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/grahamjenson/nighttroop/modules/workflow"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/aslog"
	"nighttroop.t1d.nz/utils/config"
	utilerrors "nighttroop.t1d.nz/utils/errors"
	"nighttroop.t1d.nz/utils/jobs"
	"nighttroop.t1d.nz/utils/metrics"
)

// The workflows of the server's jobs (utils/jobs): the runner starts each one by the schedule of its YAML, and sends
// its run, which is the work of the job

// addJobWorkflows adds each job's workflow to the runner, with its run
func (db *ControlDB) addJobWorkflows(config *config.ServerConfig) error {
	return errors.Join(db.addDeleteExpiredNoticesJob(), db.addTrimWorkflowsJob(), db.addTrimLogsJob(config), db.addMeasureSitesJob(),
		db.addSummariseJobsJob(config), db.addBackupSitesJob(), db.addCheckAlarmsJob(), db.addSumRefusedRequestsJob())
}

// addCheckAlarmsJob adds the job that checks the alarms of every site, whose run the server gives (CheckAlarms). A
// server with no background jobs, as in a test, gives none: then the job does nothing.
func (db *ControlDB) addCheckAlarmsJob() error {
	return db.addJob(jobs.CheckAlarmsMachine, map[string]SendEffect{"run": func(ctx context.Context, _ WorkflowEffect) (any, error) {
		if db.CheckAlarms == nil {
			return nil, nil
		}
		return nil, db.CheckAlarms(ctx)
	}})
}

// addSumRefusedRequestsJob adds the job that logs a summary of the requests refused before they signed in, which are
// each only a debug log
func (db *ControlDB) addSumRefusedRequestsJob() error {
	return db.addJob(jobs.SumRefusedRequestsMachine, map[string]SendEffect{"run": func(ctx context.Context, _ WorkflowEffect) (any, error) {
		aslog.RefusedRequests.Flush(ctx)
		return nil, nil
	}})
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
		return nil, errors.Join(db.BuildDailyReports(ctx, after), db.SummariseWorkflows(ctx, time.Now()))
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

// WorkflowStatsQueue is the queue of the daily stats of the workflows, as cron is that of the cron jobs, and
// EffectStatsQueue that of their effects, whose job is the kind of the workflow, "." and the effect
const WorkflowStatsQueue, EffectStatsQueue = "workflow", "effect"

// failedEffectsRead is how many failed effects of two days a summary reads for their errors, the newest
const failedEffectsRead = 1000

// SummariseWorkflows keeps the daily stats of the workflows and of their effects in job_stats_daily, with those of the
// cron jobs, so the Job Stats page and reports read them all, and a control admin sees what does not work:
//   - for each kind, and each day (UTC) that a workflow of it ended in: how many ended, how many of them in the state
//     failed, and how long they were open;
//   - for each effect of each kind, as the pushes of the alarms or the sync of a connector, and each day that it was
//     made in: how many are done, how many were not sent, and how long they took. A workflow that stays open for days,
//     as an identity's alarms, is thus in the stats by what it sends;
//   - with both, the day's newest errors of the effects that were not sent, each with its site and its workflow.
//
// It counts yesterday and today again at each run, which is before a workflow of those days is deleted, so a run that
// is repeated or missed changes nothing.
func (db *ControlDB) SummariseWorkflows(ctx context.Context, now time.Time) error {
	q, from := db.Workflows.Queries, now.UTC().Truncate(24*time.Hour).AddDate(0, 0, -1).UnixMilli()
	failed, err := q.FailedEffectsOfDays(ctx, workflowdb.FailedEffectsOfDaysParams{From: from, Limit: failedEffectsRead})
	if err != nil {
		return fmt.Errorf("the failed effects of the workflows were not read: %w", err)
	}
	// The errors of a day's workflows of a kind, and of its effects, newest first, as a full list takes no more
	failures := map[string]utilerrors.ErrorList{}
	for _, f := range failed {
		var why struct{ Error string }
		if f.ResultJson != nil {
			_ = json.Unmarshal([]byte(*f.ResultJson), &why)
		}
		text := fmt.Sprintf("site %s, workflow %s, %s: %s", f.SiteID, f.WorkflowID, f.Name, cmp.Or(why.Error, "not sent before it expired"))
		for _, key := range []string{f.Day + "::" + WorkflowStatsQueue + "::" + f.Kind, f.Day + "::" + EffectStatsQueue + "::" + f.Kind + "." + f.Name} {
			failures[key] = failures[key].Add(text)
		}
	}
	set := func(key string, total, failed int64, sum, squares float64) error {
		errs := failures[key]
		if errs == nil {
			errs = utilerrors.ErrorList{}
		}
		if err := q.SetJobStatsDaily(ctx, workflowdb.SetJobStatsDailyParams{DayQueueJob: key, TotalJobs: total, TotalSuccess: total - failed,
			TotalFailed: failed, DurationSum: sum, DurationSquaredSum: squares, Errors: errs}); err != nil {
			return fmt.Errorf("the stats %s were not kept: %w", key, err)
		}
		return nil
	}
	stats, err := q.WorkflowStatsOfDays(ctx, workflowdb.WorkflowStatsOfDaysParams{From: from})
	if err != nil {
		return fmt.Errorf("the workflows were not counted: %w", err)
	}
	for _, s := range stats {
		if err := set(s.Day+"::"+WorkflowStatsQueue+"::"+s.Kind, s.Total, s.Failed, s.DurationSum, s.DurationSquaredSum); err != nil {
			return err
		}
	}
	effects, err := q.EffectStatsOfDays(ctx, workflowdb.EffectStatsOfDaysParams{From: from})
	if err != nil {
		return fmt.Errorf("the effects of the workflows were not counted: %w", err)
	}
	for _, s := range effects {
		if err := set(s.Day+"::"+EffectStatsQueue+"::"+s.Kind+"."+s.Name, s.Total, s.Failed, s.DurationSum, s.DurationSquaredSum); err != nil {
			return err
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
