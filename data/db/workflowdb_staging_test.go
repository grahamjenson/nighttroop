package db_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/testutils"
)

// A server keeps its workflows when it starts again, but a staging server starts with none, so a workflow changed in
// place needs no new version on staging. It keeps the daily stats and the runs of the cron jobs, which are tables of
// the same DB. A start also removes the jobs DB, which had those tables before
func TestStagingStartsWithNoWorkflowsAndKeepsItsJobStats(t *testing.T) {
	// A copy of the test config, with its DBs in files, as a test's are in memory
	cfg := *testutils.GetTestServerConfig()
	cfg.Mode, cfg.DataDir = consts.Development, t.TempDir()
	ctx := t.Context()
	controlDB, err := db.NewControlDB(ctx, &cfg)
	require.NoError(t, err)
	id, err := db.StartWorkflow(ctx, controlDB.Workflows, pingMachine(t), db.WorkflowOf{SiteID: "site"}, pinged{}, 0)
	require.NoError(t, err)
	require.NoError(t, controlDB.Workflows.Queries.SetJobStatsDaily(ctx, workflowdb.SetJobStatsDailyParams{DayQueueJob: "2026-12-24::cron::CheckAlarms", TotalJobs: 3}))
	oldJobs := filepath.Join(cfg.DBDir(), "jobsdb.sqlite")
	require.NoError(t, os.WriteFile(oldJobs, []byte("the old jobs DB"), 0o600))

	reopen := func() *db.ControlDB {
		require.NoError(t, controlDB.Close())
		var err error
		controlDB, err = db.NewControlDB(ctx, &cfg)
		require.NoError(t, err)
		return controlDB
	}
	_, err = reopen().Workflows.Queries.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: id})
	assert.NoError(t, err, "a test server keeps its workflows")
	assert.NoFileExists(t, oldJobs)

	cfg.Mode = consts.Staging
	_, err = reopen().Workflows.Queries.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: id})
	assert.Error(t, err, "a staging server starts with no workflows")
	stats, err := controlDB.Workflows.Queries.GetJobStatsDaily(ctx, workflowdb.GetJobStatsDailyParams{DayQueueJob: "2026-12-24::cron::CheckAlarms"})
	require.NoError(t, err, "and keeps its job stats")
	assert.EqualValues(t, 3, stats.TotalJobs)
	require.NoError(t, controlDB.Close())
}
