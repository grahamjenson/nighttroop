package db_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/utils/testutils"
)

// A server from before the alarms moved to the workflow DB left its alarms DB on the disk: the start deletes it, with
// its write-ahead log, and no other file of the DB directory
func TestStartDeletesTheOldAlarmsDB(t *testing.T) {
	cfg := *testutils.GetTestServerConfig()
	cfg.DataDir = t.TempDir()
	require.NoError(t, os.MkdirAll(cfg.DBDir(), 0o700))
	old := []string{"alarmsdb.sqlite", "alarmsdb.sqlite-wal", "alarmsdb.sqlite-shm"}
	kept := []string{"workflowdb.sqlite", "alarmsdb.sqlite.unopened-1"}
	for _, name := range append(old, kept...) {
		require.NoError(t, os.WriteFile(filepath.Join(cfg.DBDir(), name), []byte("a DB"), 0o600))
	}

	controlDB, err := db.NewControlDB(t.Context(), &cfg)
	require.NoError(t, err)
	t.Cleanup(func() { controlDB.Close() })

	for _, name := range old {
		require.NoFileExists(t, filepath.Join(cfg.DBDir(), name))
	}
	for _, name := range kept {
		require.FileExists(t, filepath.Join(cfg.DBDir(), name))
	}

	// A server with no alarms DB starts as before
	again, err := db.NewControlDB(t.Context(), &cfg)
	require.NoError(t, err)
	require.NoError(t, again.Close())
}
