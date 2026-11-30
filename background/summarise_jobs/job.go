package summarise_jobs

import (
	"context"
	"fmt"
	"log/slog"

	"nighttroop.t1d.nz/background/cron"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/utils/config"
)

type SummariseJobManager struct {
	UpkeepIntervalInSeconds int
	// SummariseAfterSeconds is how long a finished job is kept before it is summarised, none in tests so they see the stats at once
	SummariseAfterSeconds int64
	JobsDB                *db.JobsDB
}

func SetupSummariseJobManager(config *config.ServerConfig, controlDB *db.ControlDB) *SummariseJobManager {
	jobs := &SummariseJobManager{
		UpkeepIntervalInSeconds: config.UpkeepIntervalInSeconds,
		SummariseAfterSeconds:   60,
		JobsDB:                  controlDB.Jobs,
	}
	if config.IsTest() {
		jobs.SummariseAfterSeconds = 0
	}
	return jobs
}

func (t *SummariseJobManager) SetupCron(c cron.CronScheduler) {
	summariseCron := fmt.Sprintf("@every %ds", t.UpkeepIntervalInSeconds)
	c.AddFunc("SummariseJobs", summariseCron, func(ctx context.Context) error {
		err := t.JobsDB.BuildDailyReports(ctx, t.SummariseAfterSeconds)
		if err != nil {
			slog.ErrorContext(ctx, "Error building daily reports", "error", err)
		}
		return err
	})
}
