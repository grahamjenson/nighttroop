package db

import (
	"context"
	"fmt"
	"time"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/jobs"
)

// The workflows of the server's jobs (utils/jobs): the runner starts each one by the schedule of its YAML, and sends
// its run, which is the work of the job

// addJobWorkflows adds each job's workflow to the runner, with its run
func (db *ControlDB) addJobWorkflows() error {
	m, err := jobs.DeleteExpiredNoticesMachine()
	if err != nil {
		return err
	}
	return db.WorkflowRunner.Add(KindOf(m), map[string]SendEffect{"run": db.deleteExpiredNotices})
}

// deleteExpiredNotices deletes the notices past the time they expire at, and is how many
func (db *ControlDB) deleteExpiredNotices(ctx context.Context, _ WorkflowEffect) (any, error) {
	deleted, err := db.Queries.DeleteExpiredNotices(ctx, controldb.DeleteExpiredNoticesParams{Now: time.Now().UnixMilli()})
	if err != nil {
		return nil, fmt.Errorf("the expired notices were not deleted: %w", err)
	}
	return map[string]int64{"deleted": deleted}, nil
}
