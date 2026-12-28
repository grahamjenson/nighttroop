// Package check_resources watches the server's CPU, memory and disk, warning the control site when one gets high
package check_resources

import (
	"context"
	"log/slog"
	"runtime"
	"time"

	"nighttroop.t1d.nz/background/cron"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/livedb"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/metrics"
	"nighttroop.t1d.nz/utils/page"
	"nighttroop.t1d.nz/utils/usage"
)

// sampleEvery is how often the CPU is sampled, to see how long it stays pegged. checkEach is how many samples are
// between checks of the server's resources, 30 seconds, and firstCheck the sample at which the first check is, 10
// seconds after start: the first sample only starts the CPU's measure
const (
	sampleEvery = 5 * time.Second
	checkEach   = 6
	firstCheck  = 2
)

// SetupCron samples the server's CPU every 5 seconds, and checks its resources at each sixth sample, the first 10
// seconds after start: one job, as a check reports what the samples since the last one found. The sites are measured
// by a job that is a workflow (measure_sites). It returns a check for a test to run at once, as a run of the job
// is a check only at each sixth
func SetupCron(c cron.CronScheduler, cfg *config.ServerConfig, controlDB *db.ControlDB) (checkNow func(ctx context.Context) error) {
	samples := 0
	c.AddFunc("CheckResources", "@every "+sampleEvery.String(), func(ctx context.Context) error {
		now := time.Now()
		cfg.Usage.SampleCPU(now, runtime.NumCPU())
		if samples++; !isCheck(samples) {
			return nil
		}
		return Check(ctx, cfg, controlDB, now)
	})
	return func(ctx context.Context) error { return Check(ctx, cfg, controlDB, time.Now()) }
}

// isCheck is whether the server's resources are checked at this sample, counted from 1
func isCheck(sample int) bool {
	return sample >= firstCheck && (sample-firstCheck)%checkEach == 0
}

// Check reads the CPU sampled since the last check, the memory used, the goroutines running and the DBs' disk, keeping them in the live DB and
// recording an event for each that went over its alert level or came back under it
func Check(ctx context.Context, cfg *config.ServerConfig, controlDB *db.ControlDB, now time.Time) error {
	cpu, pegged := cfg.Usage.TakeCPU()
	reading := livedb.CreateResourceReadingParams{At: now.UnixMilli(), CPUPercent: cpu, CPUPeggedSeconds: int64(pegged.Seconds()),
		Goroutines: int64(runtime.NumGoroutine())}
	if used, total, ok := usage.Memory(); ok {
		reading.MemoryPercent, reading.MemoryTotalBytes = new(100*used/total), new(int64(total))
	}
	// The DB folder's disk, or the working folder's before the DB folder is made
	used, total, ok := usage.Disk(cfg.DBDir())
	if !ok {
		used, total, ok = usage.Disk(".")
	}
	if ok {
		reading.DiskPercent, reading.DiskTotalBytes = new(100*used/total), new(int64(total))
		refuseDiskFull(ctx, cfg, controlDB, total-used)
		metrics.DiskFree(total - used)
	}
	metrics.Sites(len(controlDB.AllSites()), controlDB.UnavailableSites())
	return controlDB.RecordResources(ctx, reading)
}

// refuseDiskFull keeps whether the DBs' disk, with free bytes free, is under DiskRefuseFreeMB, so sites are not created
// and site writes that add data are refused, and pages the admin when it becomes so, as only they can free space
func refuseDiskFull(ctx context.Context, cfg *config.ServerConfig, controlDB *db.ControlDB, free float64) {
	full := free < float64(cfg.DiskRefuseFreeMB)*(1<<20)
	if !controlDB.SetDiskFull(full) {
		return
	}
	if full {
		page.New(cfg.PagerDutyRoutingKey, cfg.PagerDutyEventsURL, cfg.HostName).Admin(ctx, page.SMS,
			"The DBs' disk is nearly full, so sites are not created and their writes are refused until space is freed", "free_mb", int(free)>>20)
		return
	}
	slog.InfoContext(ctx, "The DBs' disk has room again, so sites are created and written to again", "free_mb", int(free)>>20)
}
