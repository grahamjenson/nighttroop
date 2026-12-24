package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/jobs"
	"nighttroop.t1d.nz/utils/workflow"
)

// The workflows of the server's jobs (utils/jobs): the runner starts each one by the schedule of its YAML, and sends
// its run, which is the work of the job

// addJobWorkflows adds each job's workflow to the runner, with its run
func (db *ControlDB) addJobWorkflows(config *config.ServerConfig) error {
	return errors.Join(db.addDeleteExpiredNoticesJob(), db.addTrimWorkflowsJob(), db.addTrimLogsJob(config))
}

// addJob adds a job's workflow to the runner, with the sender of its run
func (db *ControlDB) addJob(load func() (*workflow.Machine[jobs.Job], error), send map[string]SendEffect) error {
	m, err := load()
	if err != nil {
		return err
	}
	return db.WorkflowRunner.Add(KindOf(m), send)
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
