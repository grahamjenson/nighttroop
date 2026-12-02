package testutils

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/consts"
)

var storedServerConfig *config.ServerConfig

func GetTestServerConfig() *config.ServerConfig {
	if storedServerConfig != nil {
		return storedServerConfig
	}

	// Tests sync a connector many times a minute, as RUN_BACKGROUND_JOBS does, and backfill a site again and again, as
	// reports_tdd.bdd does, so they set the connector sync and site backfill limits
	os.Setenv("CONNECTOR_SYNC_PER_MINUTE_BURST", "100000")
	os.Setenv("SITE_BACKFILL_PER_MINUTE_BURST", "100000")
	cfg, err := config.NewServerConfig()
	if err != nil {
		panic(err)
	}
	// Force Test Mode
	cfg.Mode = consts.Test
	// Any site can be disabled, as a test cannot wait days for one to be inactive
	cfg.DisableAfterInactivityDays = 0
	// A day's backfill is enough to test, and keeps it from slowing the browser scenarios running beside it
	cfg.BackfillDays = 1
	cfg.DataDir = testDataDir()

	storedServerConfig = cfg
	return storedServerConfig
}

// testDataDirs are the data folders of the test runs, in the temp folder
const testDataDirs = "nighttroop-test-"

// testDataDir is a new data folder for this run's backups, so a test leaves no .dbs folder in its package. Nothing
// says when a test binary ends, so each run removes the folders of the runs of a day ago or more.
func testDataDir() string {
	stale, _ := filepath.Glob(filepath.Join(os.TempDir(), testDataDirs+"*"))
	for _, dir := range stale {
		if info, err := os.Stat(dir); err == nil && time.Since(info.ModTime()) > 24*time.Hour {
			_ = os.RemoveAll(dir)
		}
	}
	dir, err := os.MkdirTemp("", testDataDirs)
	if err != nil {
		panic(err)
	}
	return dir
}

// NewControlDB is the test config and a new control DB for it, failing the test if the DB cannot be made
func NewControlDB(t testing.TB) (*config.ServerConfig, *db.ControlDB) {
	t.Helper()
	cfg := GetTestServerConfig()
	controlDB, err := db.NewControlDB(t.Context(), cfg)
	if err != nil {
		t.Fatalf("cannot create control db: %v", err)
	}
	if err := controlDB.SeedDevAdmin(t.Context()); err != nil {
		t.Fatalf("cannot create the control admin: %v", err)
	}
	return cfg, controlDB
}

// NewControlDBWithSite is NewControlDB with a site created in it
func NewControlDBWithSite(t testing.TB) (*config.ServerConfig, *db.ControlDB, *db.SiteCreateResult) {
	t.Helper()
	cfg, controlDB := NewControlDB(t)
	site, err := controlDB.CreateSite(t.Context())
	if err != nil {
		t.Fatalf("cannot create site db: %v", err)
	}
	return cfg, controlDB, site
}
