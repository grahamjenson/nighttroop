// Package notices deletes the notices that have expired
package notices

import (
	"context"
	"log/slog"
	"time"

	"nighttroop.t1d.nz/background/cron"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
)

// SetupCron deletes, every 10 minutes, the notices past the time they expire at. A site stops showing one at
// that time, so this only keeps the table to the notices in use.
func SetupCron(c cron.CronScheduler, controlDB *db.ControlDB) {
	c.AddFunc("DeleteExpiredNotices", "@every 10m", func(ctx context.Context) error {
		deleted, err := controlDB.Queries.DeleteExpiredNotices(ctx, controldb.DeleteExpiredNoticesParams{Now: time.Now().UnixMilli()})
		if deleted > 0 {
			slog.InfoContext(ctx, "Deleted expired notices", "notices", deleted)
		}
		return err
	})
}
