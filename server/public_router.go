package server

import (
	"net/http"
	"nighttroop.t1d.nz/utils/pipeline"

	"github.com/go-chi/chi/v5"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/server/assets/static"
	"nighttroop.t1d.nz/server/publicapi"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/httputils"
)

func NewPublicRouter(controlDB *db.ControlDB, config *config.ServerConfig) chi.Router {
	r := chi.NewRouter()
	r.Use(pipeline.Of("public", httputils.StandardSteps(config, controlDB))...)

	static.AddStaticRoutes(r)

	r.Get("/", publicapi.GETMainPageHandler(controlDB))
	r.Get("/health", publicapi.GETHealthHandler(controlDB))
	r.Get("/ready", publicapi.GETReadyHandler(controlDB, config))
	publicapi.FooterRoutes(r, config)

	// Creating a site, signing in and recovering are limited to the server's ALLOWED_COUNTRIES
	countries := pipeline.Some("public", "allowed_countries", httputils.AllowedCountriesMiddleware(config))
	createSite := countries(publicapi.POSTCreateSiteHandler(controlDB, config))
	r.Method(http.MethodPost, "/site", createSite)
	r.Mount(publicV1, newPublicV1Router(createSite))
	r.Post("/site/totp", publicapi.POSTCheckTOTPHandler(config))
	r.Get("/recover", publicapi.GETRecoverSitePageHandler())
	r.With(countries).Post("/recover", publicapi.POSTRecoverSiteHandler(controlDB, config))

	// Not served here yet: documentation pages, and pages for search engines beyond robots.txt
	return r
}

// publicV1 is where the public host serves version 1 of Nighttroop's JSON API. A site's Nightscout host serves
// Nightscout's own /api/v1, which is another API: the main router sends each host to its own router, so the two never
// meet.
const publicV1 = "/api/v1"

// newPublicV1Router is the public host's /api/v1. A v1 path, its parameters and its answers never change in a way that
// breaks a client, while the unversioned paths are the pages' own and can. A v1 route is served by the handler of the
// page's path, behind the same middleware, and always answers as it does to Accept: application/json. Add the public
// host's later v1 endpoints here.
func newPublicV1Router(createSite http.Handler) chi.Router {
	r := chi.NewRouter()
	r.Use(pipeline.Some("public", "answer_json", answerJSON))
	r.Method(http.MethodPost, "/site", createSite)
	return r
}

// answerJSON serves a request as one that accepts JSON, whatever it says it accepts, so a client with a form's
// Content-Type, or a browser's Accept, is not answered with a page
func answerJSON(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.Clone(r.Context())
		r.Header.Set("Accept", "application/json")
		next.ServeHTTP(w, r)
	})
}
