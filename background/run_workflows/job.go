// Package run_workflows steps the workflows that are due and sends their effects (data/db WorkflowRunner)
package run_workflows

import (
	"context"
	"time"

	"nighttroop.t1d.nz/background/cron"
	"nighttroop.t1d.nz/data/db"
)

// Every is how often the workflows are run: a wait that ends, or an effect to try again, is late by at most this and
// the time the run takes, as a run steps each workflow that is due
const Every = 5 * time.Second

// SetupCron runs the workflows every Every. The runner logs what each round of a run did, and each cause of a workflow
// that failed one time, and the job's error is those causes. An effect that was not sent is tried again, and is a log
// line, not the job's error. Each send is at the time of the runner's clock (db.WorkflowRunner.Clock), not at the time
// the run started.
func SetupCron(c cron.CronScheduler, controlDB *db.ControlDB) {
	c.AddFunc("RunWorkflows", "@every "+Every.String(), func(ctx context.Context) error {
		return controlDB.WorkflowRunner.Run(ctx, time.Now().UnixMilli())
	})
}
