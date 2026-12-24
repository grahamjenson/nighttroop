package trim_logs

import (
	"context"

	"nighttroop.t1d.nz/background/cron"
	"nighttroop.t1d.nz/utils/aslog"
)

// SetupCron logs, each minute, a summary of the requests refused before they signed in, which are each only a debug
// log. The trim of the logs DB is a workflow (utils/jobs trim_logs).
func SetupCron(c cron.CronScheduler) {
	c.AddFunc("SumRefusedRequests", "@every 1m", func(ctx context.Context) error { aslog.RefusedRequests.Flush(ctx); return nil })
}
