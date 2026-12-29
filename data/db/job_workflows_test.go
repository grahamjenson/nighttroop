package db_test

import (
	"context"
	"errors"
	"log/slog"
	"nighttroop.t1d.nz/utils/aslog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/logsdb"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/testutils"
)

// The runner starts the job that deletes the expired notices by its schedule, each 10 minutes: its workflow deletes
// the notices past their time, keeps the ones still to show, and ends with how many it deleted
func TestExpiredNoticesAreDeletedByTheirSchedule(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx, q, r := t.Context(), controlDB.Queries, controlDB.WorkflowRunner
	for message, expires := range map[string]time.Duration{"over an hour ago": -time.Hour, "over a second ago": -time.Second, "in an hour": time.Hour} {
		_, err := q.CreateNotice(ctx, controldb.CreateNoticeParams{Message: message, Level: "info", SiteIdsJson: "[]", ChannelsJson: `["site_banner"]`,
			ExpiresAt: time.Now().Add(expires).UnixMilli(), CreatedByIdentityName: "admin"})
		require.NoError(t, err)
	}
	r.Clock = nil // each send is at the run's time, so the test gives the times
	const minute = int64(60_000)
	ran := func() []*workflowdb.Workflow {
		rows, err := controlDB.Workflows.Queries.SiteWorkflowsOfRange(ctx, workflowdb.SiteWorkflowsOfRangeParams{Kind: "delete_expired_notices", To: 1 << 50, Limit: 10})
		require.NoError(t, err)
		return rows
	}

	// The times are of today, as the job that deletes the old workflows runs too
	start := time.Now().UnixMilli()
	require.NoError(t, r.Run(ctx, start))
	require.NoError(t, r.Run(ctx, start+9*minute))
	require.Empty(t, ran(), "not before 10 minutes")
	kept, err := q.AllNotices(ctx)
	require.NoError(t, err)
	require.Len(t, kept, 3)

	require.NoError(t, r.Run(ctx, start+10*minute))
	require.Len(t, ran(), 1)
	require.Equal(t, "done", ran()[0].State)
	kept, err = q.AllNotices(ctx)
	require.NoError(t, err)
	require.Len(t, kept, 1)
	require.Equal(t, "in an hour", kept[0].Message)
	effect, err := controlDB.Workflows.Queries.GetWorkflowEffect(ctx, workflowdb.GetWorkflowEffectParams{WorkflowID: ran()[0].ID, EffectKey: "1.0"})
	require.NoError(t, err)
	require.JSONEq(t, `{"deleted":2}`, *effect.ResultJson)
}

// ranJob runs the runner now and a minute from now, when the schedule of a job of each minute starts its workflow, and is
// the workflow
func ranJob(t *testing.T, controlDB *db.ControlDB, kind string) *workflowdb.Workflow {
	t.Helper()
	ctx, r := t.Context(), controlDB.WorkflowRunner
	r.Clock = nil                   // each send is at the run's time, so the test gives the times
	start := time.Now().UnixMilli() // of today, as the job that deletes the old workflows runs too
	require.NoError(t, r.Run(ctx, start))
	require.NoError(t, r.Run(ctx, start+60_000))
	rows, err := controlDB.Workflows.Queries.SiteWorkflowsOfRange(ctx, workflowdb.SiteWorkflowsOfRangeParams{Kind: kind, To: 1 << 50, Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	return rows[0]
}

// The runner starts the job that trims the logs DB each minute: it keeps the newest rows of the config, as the config
// is at the run, and deletes the rows older than its days
func TestLogsDBIsTrimmedByItsSchedule(t *testing.T) {
	for name, test := range map[string]struct {
		rows, days int
		kept       []string
	}{"to its newest rows": {rows: 2, days: 90, kept: []string{"third", "second"}}, "to its days": {rows: 100, days: 2, kept: []string{"third", "second", "first"}}} {
		t.Run(name, func(t *testing.T) {
			cfg, controlDB := testutils.NewControlDB(t)
			ctx, logs := t.Context(), controlDB.Logs
			cfg.LogsDBMaxRowsPerTable, cfg.LogsDBMaxDays = test.rows, test.days
			// Oldest first, as logs are written
			for _, log := range []struct {
				message string
				age     time.Duration
			}{{"old", 49 * time.Hour}, {"first", 3 * time.Hour}, {"second", 2 * time.Hour}, {"third", time.Hour}} {
				at := time.Now().Add(-log.age).UnixMilli()
				require.NoError(t, logs.Queries.InsertLog(ctx, logsdb.InsertLogParams{Level: "info", Message: log.message, CreatedAt: at}))
			}

			require.Equal(t, "done", ranJob(t, controlDB, "trim_logs").State)
			rows, err := logs.Queries.SearchLogs(ctx, logsdb.SearchLogsParams{Limit: 10})
			require.NoError(t, err)
			var kept []string
			for _, row := range rows {
				kept = append(kept, row.Message)
			}
			require.Equal(t, test.kept, kept)
		})
	}
}

// The runner starts the job that deletes the old workflows each minute, and its run keeps how many rows it deleted
func TestWorkflowsAreTrimmedByTheirSchedule(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ran := ranJob(t, controlDB, "trim_workflows")
	require.Equal(t, "done", ran.State)
	effect, err := controlDB.Workflows.Queries.GetWorkflowEffect(t.Context(), workflowdb.GetWorkflowEffectParams{WorkflowID: ran.ID, EffectKey: "1.0"})
	require.NoError(t, err)
	require.JSONEq(t, `{"deleted":0}`, *effect.ResultJson)
}

// The runner starts the job that measures the sites each 5 minutes, or at once after ScheduleNow, as tests do, and
// it keeps the sizes of the tables of the server's DBs
func TestSitesAreMeasuredByTheirSchedule(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx, r := t.Context(), controlDB.WorkflowRunner
	r.Clock = nil // each send is at the run's time
	measured := func() []*workflowdb.Workflow {
		rows, err := controlDB.Workflows.Queries.SiteWorkflowsOfRange(ctx, workflowdb.SiteWorkflowsOfRangeParams{Kind: "measure_sites", To: 1 << 50, Limit: 10})
		require.NoError(t, err)
		return rows
	}
	require.NoError(t, r.Run(ctx, time.Now().UnixMilli()))
	require.Empty(t, measured(), "not before its time")

	r.ScheduleNow()
	require.NoError(t, r.Run(ctx, time.Now().UnixMilli()))
	require.Len(t, measured(), 1)
	require.Equal(t, "done", measured()[0].State)
}

// The runner starts the job that summarises the runs of the cron jobs each minute: a run that ended is then in the
// stats of its job and day
func TestJobsAreSummarisedByTheirSchedule(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx := t.Context()
	require.NoError(t, controlDB.Workflows.Queries.InsertSuccessfulCronJob(ctx, workflowdb.InsertSuccessfulCronJobParams{Job: "CheckAlarms",
		ConsumerFetchedAt: time.Now().UnixMilli()}))

	require.Equal(t, "done", ranJob(t, controlDB, "summarise_jobs").State)
	stats, err := controlDB.Workflows.Queries.AllJobStatsDaily(ctx)
	require.NoError(t, err)
	// With the stats of the cron job are those of the effects that the workflows sent before the summary
	cron := slices.DeleteFunc(stats, func(s *workflowdb.JobStatsDaily) bool { return !strings.Contains(s.DayQueueJob, "::cron::") })
	require.Len(t, cron, 1)
	require.Contains(t, cron[0].DayQueueJob, "CheckAlarms")
}

// The runner starts the site job each minute, with the run that the server gives. A server that gives none, as one
// with no background jobs, runs a job that does nothing. A run that fails ends the workflow in failed
func TestSitesAreBackedUpByTheirSchedule(t *testing.T) {
	for name, test := range map[string]struct {
		run   func(context.Context) error
		state string
	}{"its run": {run: func(context.Context) error { return nil }, state: "done"},
		"a run that fails": {run: func(context.Context) error { return errors.New("no S3") }, state: "failed"}, "no run": {state: "done"}} {
		t.Run(name, func(t *testing.T) {
			_, controlDB := testutils.NewControlDB(t)
			ran := 0
			if test.run != nil {
				controlDB.BackupSites = func(ctx context.Context) error { ran++; return test.run(ctx) }
			}
			require.Equal(t, test.state, ranJob(t, controlDB, "backup_sites").State)
			require.Equal(t, test.run != nil, ran == 1)
		})
	}
}

// The runner starts the check of the alarms of every site each minute, with the run that the server gives. A server
// that gives none, as one with no background jobs, runs a job that does nothing. A check that fails ends the
// workflow in failed, so the Workflows page shows it, and the next run checks again
func TestAlarmsAreCheckedByTheirSchedule(t *testing.T) {
	for name, test := range map[string]struct {
		run   func(context.Context) error
		state string
	}{"its run": {run: func(context.Context) error { return nil }, state: "done"},
		"a check that fails": {run: func(context.Context) error { return errors.New("a site DB is closed") }, state: "failed"}, "no run": {state: "done"}} {
		t.Run(name, func(t *testing.T) {
			_, controlDB := testutils.NewControlDB(t)
			ran := 0
			if test.run != nil {
				controlDB.CheckAlarms = func(ctx context.Context) error { ran++; return test.run(ctx) }
			}
			require.Equal(t, test.state, ranJob(t, controlDB, "check_alarms").State)
			require.Equal(t, test.run != nil, ran == 1)
		})
	}
}

// logged keeps the messages logged, for a test to read
type logged struct {
	slog.Handler
	messages *[]string
}

func (l logged) Enabled(context.Context, slog.Level) bool { return true }

func (l logged) Handle(_ context.Context, r slog.Record) error {
	*l.messages = append(*l.messages, r.Message)
	return nil
}

// The runner starts the job that sums the refused requests each minute: the requests counted are one log, and the
// count starts again
func TestRefusedRequestsAreSummedByTheirSchedule(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	var messages []string
	before := slog.Default()
	slog.SetDefault(slog.New(logged{Handler: slog.DiscardHandler, messages: &messages}))
	t.Cleanup(func() { slog.SetDefault(before) })
	sums := func() (count int) {
		for _, message := range messages {
			if message == "Unauthenticated requests refused" {
				count++
			}
		}
		return count
	}

	aslog.RefusedRequests.Add("no token", 401, "/api/v1/entries")
	require.Equal(t, "done", ranJob(t, controlDB, "sum_refused_requests").State)
	require.Equal(t, 1, sums())
	aslog.RefusedRequests.Flush(t.Context())
	require.Equal(t, 1, sums(), "the job started the count again")
}

// The workflows that ended are in the daily stats, by their kind, with those of the cron jobs: how many
// ended, and how many in the state failed. So are their effects, by the kind and the effect: how many are done, how
// many were not sent, and why. A summary that runs again counts the same workflows again, and changes nothing
func TestWorkflowsAreSummarisedEachDay(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx := t.Context()
	controlDB.BackupSites = func(context.Context) error { return errors.New("no S3") }
	require.Equal(t, "failed", ranJob(t, controlDB, "backup_sites").State)

	for range 2 {
		require.NoError(t, controlDB.SummariseWorkflows(ctx, time.Now().Add(time.Minute)))
		stats, err := controlDB.Workflows.Queries.AllJobStatsDaily(ctx)
		require.NoError(t, err)
		byJob := map[string]*workflowdb.JobStatsDaily{}
		for _, s := range stats {
			byJob[strings.SplitN(s.DayQueueJob, "::", 2)[1]] = s
		}
		require.EqualValues(t, 1, byJob["workflow::backup_sites"].TotalJobs)
		require.EqualValues(t, 1, byJob["workflow::backup_sites"].TotalFailed)
		require.EqualValues(t, 0, byJob["workflow::backup_sites"].TotalSuccess)
		require.EqualValues(t, 1, byJob["workflow::trim_logs"].TotalJobs)
		require.EqualValues(t, 1, byJob["workflow::trim_logs"].TotalSuccess)
		require.Empty(t, byJob["workflow::trim_logs"].Errors)

		// Each effect of each kind has its stats too, and what was not sent says why, for which site and workflow
		run := byJob["effect::backup_sites.run"]
		require.EqualValues(t, 1, run.TotalJobs)
		require.EqualValues(t, 1, run.TotalFailed)
		require.Len(t, run.Errors, 1)
		require.Regexp(t, `^site , workflow backup_sites_\w+, run: .*no S3`, run.Errors[0])
		require.Equal(t, run.Errors, byJob["workflow::backup_sites"].Errors)
		require.EqualValues(t, 1, byJob["effect::trim_logs.run"].TotalSuccess)
		require.Empty(t, byJob["effect::trim_logs.run"].Errors)
	}
}

// A workflow of a job is deleted 72 hours after it ended, the keep of its YAML, not after the 2160 hours of an alarming one
func TestScheduledWorkflowsAreTrimmedAfter72Hours(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx := t.Context()
	ranJob(t, controlDB, "trim_logs")
	kept := func() int {
		rows, err := controlDB.Workflows.Queries.SiteWorkflowsOfRange(ctx, workflowdb.SiteWorkflowsOfRangeParams{Kind: "trim_logs", To: 1 << 50, Limit: 10})
		require.NoError(t, err)
		return len(rows)
	}
	_, err := controlDB.TrimWorkflows(ctx, time.Now().Add(71*time.Hour))
	require.NoError(t, err)
	require.Equal(t, 1, kept())
	deleted, err := controlDB.TrimWorkflows(ctx, time.Now().Add(73*time.Hour))
	require.NoError(t, err)
	require.Equal(t, 0, kept())
	require.Positive(t, deleted)
}
