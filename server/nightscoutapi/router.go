package nightscoutapi

import (
	"encoding/json"
	"net/http"
	"nighttroop.t1d.nz/utils/pipeline"

	"github.com/go-chi/chi/v5"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/server/nightscoutapi/nsapi/nsv1"
	"nighttroop.t1d.nz/server/nightscoutapi/nsapi/nsv2"
	"nighttroop.t1d.nz/server/nightscoutapi/nsapi/nsv3"
	"nighttroop.t1d.nz/server/nightscoutapi/nsapi/nswebsockets"
	"nighttroop.t1d.nz/server/nightscoutapi/nsutils"
	"nighttroop.t1d.nz/utils/aslog"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/httputils"
)

func NewNightscoutRouter(controlDB *db.ControlDB, config *config.ServerConfig) chi.Router {
	websocket := nswebsockets.NewWebsocket(controlDB, config, AllCollections(), jwtIdentity, legacyTokenIdentity)
	store := NewNightTroopAPIStore()

	r := chi.NewRouter()
	// Nightscout's clients read glucose as mg/dL whatever its units, so the API always reads and writes mg/dL
	steps := httputils.StandardSteps(config, controlDB)
	steps["mgdl"] = httputils.MgdlUnitsMiddleware
	r.Use(pipeline.Of("nightscout", steps, "nightscout.open", "nightscout.token")...)
	// Requests with no token are limited by their IP, so an IP spamming them cannot spend the site's own limit; requests
	// with one spend it only if their auth fails, so a device's uploads are not limited as if it had no token
	r.Group(func(r chi.Router) {
		r.Use(pipeline.Of("nightscout.open", pipeline.Steps{"site_unauth_rate_limit": httputils.SiteUnauthRateLimitMiddleware(config)})...)
		// Socket.IO clients authorize with an event, not on each request
		r.Handle("/socket.io/", websocket)
		// As in Nightscout, v3's version needs no token: Nightguard asks it without one to see if v3 is there
		r.Get("/api/v3/version", nsv3.Version)
		// Nightscout serves its web app at its root, which LoopFollow's Nightscout tab opens, so it goes to the site's pages
		r.Get("/", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, config.SiteURL(httputils.GetSiteContext(r.Context()).SiteID), http.StatusFound)
		})
	})

	// make sure to check auth for JWT/token param/token URL param

	r.Group(func(r chi.Router) {
		r.Use(pipeline.Of("nightscout.token", pipeline.Steps{
			"nightscout_auth": NightscoutAuthMiddleware(config),
			"site_rate_limit": httputils.SiteRateLimitMiddleware(config),
			// Every write here is to the site's DB, so one that adds to it is refused while it is far over its storage
			"refuse_writes_over_storage": httputils.RefuseWritesOverStorage,
			"seen":                       httputils.SiteIdentitySeenFlagsUpdateMiddleware(controlDB), // Updates user/identity flags
			"count_routes":               httputils.CountRoutes(config.Usage, "nightscout"),
		})...)

		r.Get("/api/v2/authorization/request/token={token}", NightscoutAuthRoute)
		r.Get("/api/v2/authorization/request/{token}", NightscoutAuthRoute)
		r.Get("/api/v3/authorization/request/token={token}", NightscoutAuthRoute)
		r.Get("/api/v3/authorization/request/{token}", NightscoutAuthRoute)

		v1Router := nsv1.NewNightscoutV1Router(store)
		v2Router := nsv2.NewNightscoutV2Router()
		v3Router := nsv3.NewNightscoutV3Router(store)

		r.Mount("/api/v1", v1Router)
		r.Mount("/api/v2", v2Router)
		r.Mount("/api/v3", v3Router)
		// Pebble and other watch faces read the newest readings at the host's /pebble
		r.Get("/pebble", nsutils.Require("api:*:read", nsv2.Pebble))
	})
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		aslog.Refuse(r.Context(), http.StatusNotFound, "", "Nightscout router 404 for path", "path", httputils.RedactPath(r.URL.Path))
		http.Error(w, "Not Found", http.StatusNotFound)
	})
	return r
}

// NightscoutAuthRoute gives the JWT of the token in its path, as Nightscout does. A request signed in with a JWT gets
// one only for a token in its path that works too, so a JWT cannot make a new JWT.
func NightscoutAuthRoute(w http.ResponseWriter, r *http.Request) {
	siteContext := httputils.GetSiteContext(r.Context())
	if siteContext.IdentityModel == nil {
		// In JSON, as every other error is and as Nightscout's 401 is
		nsutils.WriteError(w, nsutils.ErrMissingCredentials)
		return
	}

	// An identity with no Nightscout role, such as an admin, cannot use the Nightscout API
	if _, err := nsutils.NighttroopIdentityToNightscoutIdentity(siteContext.IdentityModel.Name, siteContext.IdentityModel.Role, siteContext.IdentityModel.Client); err != nil {
		http.Error(w, "Forbidden: this identity cannot use the Nightscout API", http.StatusForbidden)
		return
	}
	if !siteContext.IdentityByToken() {
		identity, err := legacyTokenIdentity(siteContext.Config, r.Context(), chi.URLParam(r, "token"))
		if err != nil {
			aslog.Refuse(r.Context(), http.StatusUnauthorized, "", "A JWT asked for a JWT without a token", "error", err.Error())
			nsutils.WriteError(w, nsutils.ErrMissingCredentials)
			return
		}
		siteContext = httputils.GetSiteContext(httputils.SetTokenIdentityInSiteContext(r.Context(), identity))
	}
	// The user should have already been verified
	response, err := nsutils.Authorization(siteContext)
	if err != nil {
		http.Error(w, "Internal Server Error: Failed to generate JWT token", http.StatusInternalServerError)
		return
	}

	jsonResponse, err := json.Marshal(response)
	if err != nil {
		http.Error(w, "Internal Server Error: Failed to marshal JSON", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Write(jsonResponse)
}
