package background

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/background/check_alarms"
	"nighttroop.t1d.nz/background/cron"
	"nighttroop.t1d.nz/utils/testutils"
)

// Stop waits for a running cron job, such as a backup, so it does not overlap the final backup or the DBs closing, and
// the jobs are known to run, for the readiness check, from their start to their stop
func TestStopWaitsForRunningCronJob(t *testing.T) {
	cfg, controlDB := testutils.NewControlDB(t)
	b := &BackGroundManager{db: controlDB, cron: cron.NewCron(controlDB.Jobs), alarms: check_alarms.NewChecker(cfg, controlDB)}
	require.False(t, controlDB.JobsRunning.Load())
	started := make(chan struct{}, 1)
	var finished atomic.Bool
	b.cron.AddFunc("slow", "@every 1s", func(context.Context) error {
		select {
		case started <- struct{}{}:
		default:
		}
		time.Sleep(500 * time.Millisecond)
		finished.Store(true)
		return nil
	})
	b.Start()
	require.True(t, controlDB.JobsRunning.Load())
	<-started

	b.Stop()
	require.True(t, finished.Load())
	require.False(t, controlDB.JobsRunning.Load())
}
