package startup

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/replica"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/page"
	"nighttroop.t1d.nz/utils/s3utils"
	"nighttroop.t1d.nz/utils/testutils"
)

// productionConfig is the config of a production server with an empty data folder and no S3
func productionConfig(t *testing.T) *config.ServerConfig {
	cfg := *testutils.GetTestServerConfig()
	cfg.Mode, cfg.DataDir = consts.Production, t.TempDir()
	return &cfg
}

// withSiteDB puts a site DB's file in cfg's data folder
func withSiteDB(t *testing.T, cfg *config.ServerConfig) {
	path := sitedb.GetPath("abcdefgh", cfg)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte("a site DB"), 0o600))
}

// Only a production server with no control admin is refused: without ALLOW_SETUP, or with site DBs, which a new server
// does not have. A server that is set up always starts, and so does every other mode.
func TestRefuseSetup(t *testing.T) {
	tests := []struct {
		name                         string
		mode                         consts.ServerMode
		allowSetup, setupDone, sites bool
		refused                      string
	}{
		{name: "a new server, allowed", mode: consts.Production, allowSetup: true},
		{name: "a server with no data, not allowed", mode: consts.Production, refused: "ALLOW_SETUP is not true"},
		{name: "site DBs and a new control DB", mode: consts.Production, sites: true, refused: "1 site DBs are there"},
		{name: "site DBs and a new control DB, allowed", mode: consts.Production, allowSetup: true, sites: true, refused: "1 site DBs are there"},
		{name: "a server that is set up", mode: consts.Production, setupDone: true, sites: true},
		{name: "a server that is set up, with ALLOW_SETUP left on", mode: consts.Production, setupDone: true, allowSetup: true, sites: true},
		{name: "a server that is set up and has no site", mode: consts.Production, setupDone: true},
		{name: "development", mode: consts.Development, sites: true},
		{name: "staging", mode: consts.Staging, sites: true},
		{name: "test", mode: consts.Test},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := productionConfig(t)
			cfg.Mode, cfg.AllowSetup = tt.mode, tt.allowSetup
			if tt.sites {
				withSiteDB(t, cfg)
			}
			err := refuseSetup(cfg, tt.setupDone)
			if tt.refused == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.refused)
			require.ErrorContains(t, err, cfg.DBDir(), "the error names the folder")
		})
	}
}

// A production server whose data folder is empty, as a volume that is not mounted, does not start in setup: with S3
// its control DB is restored from its replica, and without one it starts only when ALLOW_SETUP says it is new
func TestProductionServerWithNoData(t *testing.T) {
	noPage := func(_ context.Context, _ page.Level, message string, _ ...any) { t.Fatalf("paged: %s", message) }
	open := func(t *testing.T, cfg *config.ServerConfig, control *replica.Replica) (*db.ControlDB, error) {
		require.NoError(t, restoreFromS3(t.Context(), cfg, control, noPage))
		controlDB, err := openControlDB(t.Context(), cfg, s3utils.NewS3Client(cfg), control, noPage, &startSteps{})
		if err == nil {
			t.Cleanup(func() { controlDB.Close() })
		}
		return controlDB, err
	}

	t.Run("a new server with ALLOW_SETUP starts in setup", func(t *testing.T) {
		cfg := productionConfig(t)
		cfg.AllowSetup = true
		controlDB, err := open(t, cfg, nil)
		require.NoError(t, err)
		require.NotEmpty(t, controlDB.SetupCode())
	})
	t.Run("without S3 it does not start, and says what to do", func(t *testing.T) {
		cfg := productionConfig(t)
		for range 2 { // the control DB the first start made does not let the next start in
			_, err := open(t, cfg, nil)
			require.ErrorContains(t, err, "ALLOW_SETUP is not true: the server does not start in setup")
			require.ErrorContains(t, err, "DATA_DIR is not its volume")
			require.ErrorContains(t, err, "If the server is new, set ALLOW_SETUP=true")
		}
	})
	t.Run("site DBs with a new control DB do not start, with ALLOW_SETUP too", func(t *testing.T) {
		cfg := productionConfig(t)
		cfg.AllowSetup = true
		withSiteDB(t, cfg)
		_, err := open(t, cfg, nil)
		require.ErrorContains(t, err, "1 site DBs are there: the server does not start")
	})
	t.Run("with S3 and no replica it does not start, and replicates nothing", func(t *testing.T) {
		cfg, s3 := testutils.ReplicatedConfig(t)
		cfg.Mode = consts.Production
		_, err := open(t, cfg, replica.New(cfg, s3))
		require.ErrorContains(t, err, "ALLOW_SETUP is not true")
		require.Empty(t, testutils.ControlReplicaFiles(t, cfg, s3), "a new control DB is not replicated")
	})
	t.Run("with S3 its control DB is restored, and it starts set up", func(t *testing.T) {
		cfg, s3 := testutils.ReplicatedConfig(t)
		before, err := db.NewControlDB(t.Context(), cfg)
		require.NoError(t, err)
		require.NoError(t, before.Replicate(t.Context(), replica.New(cfg, s3)))
		require.NoError(t, before.SeedDevAdmin(t.Context()))
		require.NoError(t, before.Close())
		// The volume is lost
		require.NoError(t, os.RemoveAll(cfg.DataDir))
		cfg.Mode = consts.Production

		controlDB, err := open(t, cfg, replica.New(cfg, s3))
		require.NoError(t, err)
		require.True(t, controlDB.SetupDone())
	})
	t.Run("a server that is set up starts again with its data here", func(t *testing.T) {
		cfg := productionConfig(t)
		before, err := db.NewControlDB(t.Context(), cfg)
		require.NoError(t, err)
		require.NoError(t, before.SeedDevAdmin(t.Context()))
		require.NoError(t, before.Close())
		withSiteDB(t, cfg)

		controlDB, err := open(t, cfg, nil)
		require.NoError(t, err)
		require.True(t, controlDB.SetupDone())
	})
}

// A start answers requests before it starts the background jobs, its last step, and logs each step as it begins with
// how long the step before took
func TestAcceptThenStartJobs(t *testing.T) {
	var logs bytes.Buffer
	testutils.UseLogHandler(t, slog.NewTextHandler(&logs, nil))
	starting := &startingHandler{}
	get := func() int {
		recorder := httptest.NewRecorder()
		starting.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/health", nil))
		return recorder.Code
	}
	require.Equal(t, http.StatusServiceUnavailable, get())
	jobsStarted := false
	acceptThenStartJobs(starting, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }),
		&startSteps{name: "5.7 start to restore unavailable sites, and 5.8 make the admin"}, func() {
			require.Equal(t, http.StatusOK, get(), "requests are answered before the jobs start")
			jobsStarted = true
		})
	require.True(t, jobsStarted)

	lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
	require.Len(t, lines, 3, logs.String())
	for i, want := range []string{
		`msg="Start step" done="5.7 start to restore unavailable sites, and 5.8 make the admin" ms=`,
		`done="5.9 accept requests" ms=`,
		`done="5.10 start the background jobs" ms=`,
	} {
		require.Contains(t, lines[i], want)
	}
	require.Contains(t, lines[0], `next="5.9 accept requests"`)
	require.Contains(t, lines[2], "next=started")
}
