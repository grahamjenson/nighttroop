package publicapi

import (
	"net/http"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/consts"
)

// GETHealthHandler is whether the server is up and its control DB answers, for Fly's health check and the deploy
// workflows. A server is only up once every DB is opened, so a deploy of a release that cannot start fails, and Fly
// does not go back to the release before; until then main's startingHandler answers it 503 "starting".
func GETHealthHandler(controlDB *db.ControlDB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if controlDB.SQLiteDB.PingContext(r.Context()) != nil {
			apiutils.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
			return
		}
		apiutils.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	}
}

// Ready is what a server serves, for a deploy to check once it is healthy. It has counts only, and no site's ID.
type Ready struct {
	// Status is ok, or setup for a server with no control admin, which serves no site, or degraded
	Status  string `json:"status"`
	Version string `json:"version"`
	// ControlDB is ok or unavailable
	ControlDB        string `json:"control_db"`
	SitesOpen        int    `json:"sites_open"`
	SitesUnavailable int    `json:"sites_unavailable"`
	// BackgroundJobs is running or stopped
	BackgroundJobs string `json:"background_jobs"`
	// S3 is ok, off without S3_URL, or down when the server runs without the S3 it is set to use
	S3 string `json:"s3"`
}

// GETReadyHandler is whether the server serves its data, in its status: ok only when its control DB answers, it is set
// up, every site's DB is open, its background jobs run and its S3, if set, works. It is 200 whatever the status, as a
// 5xx is recorded as an error, which anyone could then fill the errors with. It reads only what the server holds in
// memory and pings the control DB, as the health check does, and each IP's requests are limited as any other's.
func GETReadyHandler(controlDB *db.ControlDB, config *config.ServerConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ready := Ready{Status: "ok", Version: consts.Version, ControlDB: "ok", SitesOpen: controlDB.GetNSitesDBs(),
			SitesUnavailable: controlDB.CountUnavailableSites(), BackgroundJobs: "running", S3: "ok"}
		if controlDB.SQLiteDB.PingContext(r.Context()) != nil {
			ready.ControlDB, ready.Status = "unavailable", "degraded"
		}
		if !controlDB.JobsRunning.Load() {
			ready.BackgroundJobs, ready.Status = "stopped", "degraded"
		}
		if config.S3URL == "" {
			ready.S3 = "off"
		} else if !config.Status.S3Working {
			ready.S3, ready.Status = "down", "degraded"
		}
		if ready.SitesUnavailable > 0 {
			ready.Status = "degraded"
		}
		if !controlDB.SetupDone() {
			ready.Status = "setup"
		}
		apiutils.WriteJSON(w, http.StatusOK, ready)
	}
}
