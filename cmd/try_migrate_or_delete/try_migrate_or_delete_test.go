package main

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/sql/migrateup"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/data/sql/workflowdb"
)

// newDB is a DB of a kind at path in the data folder's DB folder, opened as the server opens it
func newDB(t *testing.T, dataDir, path, name string) {
	t.Helper()
	require.NoError(t, openers[name](context.Background(), filepath.Join(dataDir, "db", path)))
}

func TestTryMigrateOrDelete(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	require.NoError(t, tryMigrateOrDelete(ctx, dataDir), "a server with no DBs yet is left as it is")

	// The DBs a server makes, and its other files, are kept
	for _, name := range []string{"controldb", "workflowdb", "logsdb"} {
		newDB(t, dataDir, name+".sqlite", name)
	}
	newDB(t, dataDir, "site/a/abcdefgh.sqlite", "sitedb")
	newDB(t, dataDir, "site/c/cdefghij.sqlite", "sitedb")
	backup := filepath.Join(dataDir, "backup", "controldb.sqlite")
	require.NoError(t, os.MkdirAll(filepath.Dir(backup), 0o700))
	require.NoError(t, os.WriteFile(backup, []byte("a backup"), 0o600))
	sitePrepared = false
	require.NoError(t, tryMigrateOrDelete(ctx, dataDir))
	require.FileExists(t, filepath.Join(dataDir, "db", "controldb.sqlite"))
	require.FileExists(t, filepath.Join(dataDir, "db", "site/a/abcdefgh.sqlite"))
	require.FileExists(t, backup)
	require.True(t, sitePrepared, "site DBs have their queries prepared once")

	// A site DB whose tables its queries do not fit, as one made before a migration was edited, deletes every DB and
	// backup, not only it
	newDB(t, dataDir, "site/b/bcdefghi.sqlite", "workflowdb")
	require.NoError(t, tryMigrateOrDelete(ctx, dataDir))
	require.NoDirExists(t, filepath.Join(dataDir, "db"))
	require.NoDirExists(t, filepath.Join(dataDir, "backup"))
}

// editedMigrations are the site DB's migrations with old replaced by new in each, as before a migration was edited
func editedMigrations(t *testing.T, old, new string) fstest.MapFS {
	t.Helper()
	fsys := fstest.MapFS{}
	edited := false
	require.NoError(t, fs.WalkDir(sitedb.Migrations, "migrations", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(sitedb.Migrations, path)
		edited = edited || strings.Contains(string(data), old)
		fsys[path] = &fstest.MapFile{Data: []byte(strings.ReplaceAll(string(data), old, new))}
		return err
	}))
	require.True(t, edited, "a migration has %q", old)
	return fsys
}

func TestTryMigrateOrDeleteChecksTheSchema(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	newDB(t, dataDir, "controldb.sqlite", "controldb")
	newDB(t, dataDir, "site/a/abcdefgh.sqlite", "sitedb")
	require.NoError(t, tryMigrateOrDelete(ctx, dataDir), "DBs with the schema their migrations make are kept")
	require.FileExists(t, filepath.Join(dataDir, "db", "site/a/abcdefgh.sqlite"))

	// A site DB made before a CHECK was changed is at the same version, and every query still works on it, but it keeps
	// the old rule, so it deletes every DB
	db, err := sitedb.OpenSqliteDB(filepath.Join(dataDir, "db", "site/b/bcdefghi.sqlite"), 0)
	require.NoError(t, err)
	require.NoError(t, migrateup.Up("sitedb", db, editedMigrations(t, "mgdl <= 1000", "mgdl <= 2000")))
	queries, err := sitedb.Prepare(ctx, db)
	require.NoError(t, err, "its queries still work")
	require.NoError(t, queries.Close())
	require.NoError(t, db.Close())
	require.ErrorContains(t, openers["sitedb"](ctx, filepath.Join(dataDir, "db", "site/b/bcdefghi.sqlite")), "mgdl <= 2000")
	require.NoError(t, tryMigrateOrDelete(ctx, dataDir))
	require.NoDirExists(t, filepath.Join(dataDir, "db"))
}

// A server from before the runs of the cron jobs moved to the workflow DB, as staging is at the deploy of the move, is
// kept: its workflow DB, at the first migration, migrates to the new tables and keeps its rows, and the old jobs DB,
// which no migration knows, is left for the server to remove at its start
func TestTryMigrateOrDeleteKeepsAServerFromBeforeTheCronJobsMoved(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	newDB(t, dataDir, "controldb.sqlite", "controldb")
	first := fstest.MapFS{}
	for _, name := range []string{"migrations/000001_init_schema.up.sql", "migrations/000001_init_schema.down.sql"} {
		data, err := fs.ReadFile(workflowdb.Migrations, name)
		require.NoError(t, err)
		first[name] = &fstest.MapFile{Data: data}
	}
	path := filepath.Join(dataDir, "db", "workflowdb.sqlite")
	db, err := workflowdb.OpenSqliteDB(path, 0)
	require.NoError(t, err)
	require.NoError(t, migrateup.Up("workflowdb", db, first))
	// Not prepared, as the queries of the new tables do not fit a DB from before them
	err = workflowdb.New(db).CreateWorkflow(ctx, workflowdb.CreateWorkflowParams{ID: "w", Kind: "alarming", Version: 1, SiteID: "site", IdentityID: 1,
		State: "asked", ContextJson: "{}", Seq: 1})
	require.NoError(t, err)
	require.NoError(t, db.Close())
	oldJobs := filepath.Join(dataDir, "db", "jobsdb.sqlite")
	require.NoError(t, os.WriteFile(oldJobs, []byte("the old jobs DB"), 0o600))

	require.NoError(t, tryMigrateOrDelete(ctx, dataDir))
	require.FileExists(t, filepath.Join(dataDir, "db", "controldb.sqlite"))
	require.FileExists(t, oldJobs)
	db, err = workflowdb.OpenSqliteDB(path, 0)
	require.NoError(t, err)
	defer db.Close()
	queries, err := workflowdb.Prepare(ctx, db)
	require.NoError(t, err)
	defer queries.Close()
	workflows, err := queries.OpenWorkflows(ctx, workflowdb.OpenWorkflowsParams{Kind: "alarming", Limit: 10})
	require.NoError(t, err)
	require.Len(t, workflows, 1)
	jobs, err := queries.SearchJobs(ctx, workflowdb.SearchJobsParams{Limit: 10})
	require.NoError(t, err)
	require.Empty(t, jobs)
}
