package cron

import (
	"context"
	"fmt"
	"log/slog"
	"runtime"
	"time"

	"github.com/robfig/cron/v3"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/jobsdb"
	"nighttroop.t1d.nz/utils/aslog"
	"nighttroop.t1d.nz/utils/errors"
	"nighttroop.t1d.nz/utils/metrics"
)

// CronScheduler runs jobs on a schedule. Each run's context logs the job's name and a job_id of its own.
type CronScheduler interface {
	AddFunc(name string, spec string, cmd func(ctx context.Context) error)
	// AddFuncSoon runs cmd soon after the scheduler starts, then every every
	AddFuncSoon(name string, soon time.Duration, every time.Duration, cmd func(ctx context.Context) error)
}

type ACron struct {
	*cron.Cron
	jobsDB *db.JobsDB
}

func NewCron(jobsDB *db.JobsDB) *ACron {

	return &ACron{
		Cron: cron.New(
			cron.WithSeconds(),
		),

		jobsDB: jobsDB,
	}
}

func (c *ACron) AddFunc(name string, spec string, cmd func(ctx context.Context) error) {
	_, err := c.RawAddFunc(name, spec, cmd)
	if err != nil {
		panic(fmt.Sprintf("Error adding cron function: %v", err))
	}
}

func (c *ACron) RawAddFunc(name string, spec string, cmd func(ctx context.Context) error) (cron.EntryID, error) {
	return c.Cron.AddFunc(spec, c.wrap(name, cmd))
}

func (c *ACron) AddFuncSoon(name string, soon time.Duration, every time.Duration, cmd func(ctx context.Context) error) {
	c.Cron.Schedule(&soonThenEvery{soon: soon, every: every}, cron.FuncJob(c.wrap(name, cmd)))
}

// soonThenEvery is a schedule that runs first soon after the scheduler starts, then every every
type soonThenEvery struct {
	soon, every time.Duration
	started     bool
}

func (s *soonThenEvery) Next(t time.Time) time.Time {
	if !s.started {
		s.started = true
		return t.Add(s.soon)
	}
	return t.Add(s.every)
}

// wrap runs cmd as the job name, with its own context, recording each run, and skipping a run while the last is still
// running
// See docs/background_jobs.md#runners
func (c *ACron) wrap(name string, cmd func(ctx context.Context) error) func() {
	// Skip if still running channel
	var ch = make(chan struct{}, 1)
	ch <- struct{}{}

	wrappedCmd := func() {
		startedAt := time.Now().UnixMilli()
		ctx := aslog.NewJob(context.Background(), name)
		// A failed run keeps its job_id, so the control site can link to its logs
		fail := func(err error) {
			metrics.JobRun(name, time.UnixMilli(startedAt), err)
			_, runID := aslog.IDs(ctx)
			c.jobsDB.Queries.InsertFailedCronJob(ctx, jobsdb.InsertFailedCronJobParams{
				Job:               name,
				ConsumerFetchedAt: startedAt,
				Errors:            errors.ErrorList{}.Add(err.Error()),
				RunID:             &runID,
			})
		}

		defer func() {
			if r := recover(); r != nil {
				const size = 64 << 10
				buf := make([]byte, size)
				buf = buf[:runtime.Stack(buf, false)]
				err, ok := r.(error)
				if !ok {
					err = fmt.Errorf("%v:%T", r, r)
				}
				slog.ErrorContext(ctx, "Cron: Command panicked", "stack", string(buf), "error", err)
				fail(err)
			}
		}()

		select {
		case v := <-ch:
			// Deferred so a panic in cmd still lets the next run start
			defer func() { ch <- v }()
			if err := cmd(ctx); err != nil {
				slog.ErrorContext(ctx, "Cron: Command returned error", "error", err)
				fail(err)
			} else {
				metrics.JobRun(name, time.UnixMilli(startedAt), nil)
				c.jobsDB.Queries.InsertSuccessfulCronJob(ctx, jobsdb.InsertSuccessfulCronJobParams{
					Job:               name,
					ConsumerFetchedAt: startedAt,
				})
			}
		default:
			slog.InfoContext(ctx, "Cron: Skipping execution because previous run is still in progress")
		}

	}

	return wrappedCmd
}
