package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/server/publicapi"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/testutils"
)

// /ready has the status ok only when the server serves its data: its control DB answers, it is set up, every site is
// open, its jobs run and its S3, if set, works. Any other state says what is wrong, in counts, with no site's ID. It
// is always 200, so asking a server that is not ready records no error.
func TestReady(t *testing.T) {
	testConfig, controlDB, site := testutils.NewControlDBWithSite(t)
	withoutS3 := *testConfig
	withoutS3.S3URL = ""
	shared := &withoutS3
	config := *shared
	handler := GetMainHandler(controlDB, &config)
	controlDB.JobsRunning.Store(true)
	ready := func(t *testing.T, handler http.Handler) publicapi.Ready {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/ready", nil))
		require.NotContains(t, w.Body.String(), site.SiteDB.Subdomain, "no site's ID is in the answer")
		var answer publicapi.Ready
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &answer), w.Body.String())
		require.Equal(t, http.StatusOK, w.Code)
		return answer
	}
	open := controlDB.GetNSitesDBs()
	ok := publicapi.Ready{Status: "ok", Version: consts.Version, ControlDB: "ok", SitesOpen: open, BackgroundJobs: "running", S3: "off"}

	t.Run("ok, with S3 off", func(t *testing.T) {
		answer := ready(t, handler)
		require.Equal(t, ok, answer)
		require.Equal(t, "dev", answer.Version, "a build that sets no version")
	})
	t.Run("ok, with S3 working", func(t *testing.T) {
		config.S3URL, config.Status.S3Working = "https://s3.example.com", true
		defer func() { config.S3URL, config.Status.S3Working = "", false }()
		answer := ready(t, handler)
		require.Equal(t, "ok", answer.S3)
	})
	t.Run("S3 is set and the server runs without it", func(t *testing.T) {
		config.S3URL = "https://s3.example.com"
		defer func() { config.S3URL = "" }()
		answer := ready(t, handler)
		want := ok
		want.Status, want.S3 = "degraded", "down"
		require.Equal(t, want, answer)
	})
	t.Run("the background jobs are stopped", func(t *testing.T) {
		controlDB.JobsRunning.Store(false)
		defer controlDB.JobsRunning.Store(true)
		answer := ready(t, handler)
		want := ok
		want.Status, want.BackgroundJobs = "degraded", "stopped"
		require.Equal(t, want, answer)
	})
	t.Run("a site is unavailable", func(t *testing.T) {
		controlDB.MakeSiteUnavailable(site.SiteDB.Subdomain, db.UnavailableMissing)
		answer := ready(t, handler)
		want := ok
		want.Status, want.SitesOpen, want.SitesUnavailable = "degraded", open-1, 1
		require.Equal(t, want, answer)
	})
	t.Run("a server in setup, which serves no site", func(t *testing.T) {
		config := *shared
		config.DataDir = t.TempDir()
		newDB, err := db.NewControlDB(t.Context(), &config)
		require.NoError(t, err)
		defer newDB.Close()
		newDB.JobsRunning.Store(true)
		answer := ready(t, GetMainHandler(newDB, &config))
		require.Equal(t, publicapi.Ready{Status: "setup", Version: consts.Version, ControlDB: "ok", BackgroundJobs: "running", S3: "off"}, answer)
	})
	t.Run("the control DB does not answer", func(t *testing.T) {
		config := *shared
		config.DataDir = t.TempDir()
		closedDB, err := db.NewControlDB(t.Context(), &config)
		require.NoError(t, err)
		require.NoError(t, closedDB.SeedDevAdmin(t.Context()))
		closedDB.JobsRunning.Store(true)
		handler := GetMainHandler(closedDB, &config)
		require.NoError(t, closedDB.Close())
		answer := ready(t, handler)
		require.Equal(t, "degraded", answer.Status)
		require.Equal(t, "unavailable", answer.ControlDB)
	})
}
