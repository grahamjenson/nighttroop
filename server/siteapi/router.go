package siteapi

import (
	"net/http"
	"net/url"
	"nighttroop.t1d.nz/utils/pipeline"

	"github.com/go-chi/chi/v5"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/server/assets/static"
	"nighttroop.t1d.nz/server/components/site_templ/site_reports_templ"
	"nighttroop.t1d.nz/server/publicapi"
	"nighttroop.t1d.nz/server/siteapi/siteapiutils"
	"nighttroop.t1d.nz/server/siteapi/sitecollections"
	"nighttroop.t1d.nz/server/siteapi/sitelogin"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/can"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/httputils"
)

func NewSiteRouter(controlDB *db.ControlDB, config *config.ServerConfig) chi.Router {
	r := chi.NewRouter()
	r.Use(pipeline.Of("site", httputils.StandardSteps(config, controlDB), "site.open", "site.signed_in")...)

	// Static files are embedded and cheap, so like the public and control sites only the global limits cover them
	static.AddStaticRoutes(r)

	store := sitecollections.NewSiteStore()

	// Publically available (if the person knows the subdomain) endpoints
	r.Group(func(r chi.Router) {
		// Before sign in only the IP is known, so an IP spamming logins cannot spend the site's own limit
		r.Use(pipeline.Of("site.open", pipeline.Steps{"site_unauth_rate_limit": httputils.SiteUnauthRateLimitMiddleware(config)})...)
		// Signing in and recovering are limited to the server's ALLOWED_COUNTRIES
		countries := pipeline.Some("site.open", "allowed_countries", httputils.AllowedCountriesMiddleware(config))
		r.Get("/login", sitelogin.GETLoginPageHandler())
		// A new or recovered site's credentials are shown once on its own address, which checks the admin's TOTP code too
		r.Get("/welcome", publicapi.GETWelcomeHandler())
		r.Get("/settings/account/email/verify", sitecollections.VerifySiteEmailHandler)
		r.Post("/welcome", publicapi.POSTWelcomeHandler(config))
		r.Post("/site/totp", publicapi.POSTCheckTOTPHandler(config))
		// The browser shown them adds the admin a passkey, and signs in with it
		r.With(countries).Post("/welcome/passkey/begin", sitelogin.POSTWelcomePasskeyBegin(controlDB, config))
		r.With(countries).Post("/welcome/passkey/finish", sitelogin.POSTWelcomePasskeyFinish(controlDB, config))
		publicapi.FooterRoutes(r, config)
		r.With(countries).Post("/login", sitelogin.POSTLogin(controlDB, config))
		r.With(countries).Post("/login/totp", sitelogin.POSTLoginTOTP(controlDB, config))
		// A passkey signs an identity in on its own; an identity adds its passkeys on its My Account page
		r.With(countries).Post("/login/passkey/begin", sitelogin.POSTPasskeyLoginBegin(config))
		r.With(countries).Post("/login/passkey/finish", sitelogin.POSTPasskeyLoginFinish(controlDB, config))
		// A link from control signs a control admin in as one of the site's identities, once
		r.Get("/login/assume", sitelogin.GETAssume(controlDB, config))
		// A clinician's report link opens the printable report with no sign in, until the clinician's credentials change
		r.Get("/report", sitecollections.ReportLinkHandler)
		// The backup key proves ownership, giving the site's admin new credentials
		r.With(countries).Post("/recover", sitelogin.POSTRecover(controlDB, config))
	})

	r.Group(func(r chi.Router) {
		// Nothing signed in is kept by the browser or a cache, so Back after a sign out shows no data
		r.Use(pipeline.Of("site.signed_in", pipeline.Steps{
			"no_store":     httputils.NoStore,
			"site_sign_in": siteapiutils.JWTAuthMiddleware(controlDB, config), // Checks for JWT Login and Token to Auth
			// Checks read and write rates and makes sure not over limit, once the site's own identity has signed in
			"site_rate_limit":       httputils.SiteRateLimitMiddleware(config),
			"seen":                  httputils.SiteIdentitySeenFlagsUpdateMiddleware(controlDB), // Updates user/identity flags
			"count_routes":          httputils.CountRoutes(config.Usage, "site"),
			"clinician_report_only": clinicianReportOnly,
		})...)

		// The summary is the home page
		r.Get("/", store.Collection("data", "summary").Search)
		r.Get("/summary", store.Collection("data", "summary").Search)
		r.Get("/getting-started", sitecollections.GettingStartedHandler)
		// The reports open on the summaries, as tables of their numbers, each built as it is read
		r.Get("/reports", sitecollections.SummariesReportHandler)
		r.Get("/reports/summaries", sitecollections.SummariesReportHandler)
		// The AGP report is of a day, week, fortnight or month, the week with yesterday in it at first
		r.Get("/reports/agp", sitecollections.PeriodReportHandler(site_reports_templ.Report))
		r.Get("/reports/agp/{id}", sitecollections.PeriodReportHandler(site_reports_templ.Report))
		// The overview report is of a day, week, fortnight or month too, with its days
		r.Get("/reports/overview", sitecollections.PeriodReportHandler(site_reports_templ.Overview))
		r.Get("/reports/overview/{id}", sitecollections.PeriodReportHandler(site_reports_templ.Overview))
		// The daily dose report is its own page
		r.Get("/reports/tdd", sitecollections.TDDReportHandler)
		r.Get("/reports/interventions", sitecollections.InterventionsHandler)
		r.Get("/reports/interventions/{id}", sitecollections.InterventionsHandler)
		// The printable report is the last 3 months and this one so far, a page of its own to print
		r.Get("/reports/print", sitecollections.PrintReportHandler)

		// The settings and alarms pages show the identity's own settings, and the site's to an admin. Both save to
		// /settings/site and /settings/identity.
		r.Get("/settings", store.Collection("settings", "identity").Get)
		r.Get("/settings/alarms", store.Collection("settings", "alarms").Get)
		for _, route := range []string{"site", "identity"} {
			r.Get("/settings/"+route, store.Collection("settings", route).Get)
			r.Post("/settings/"+route, store.Collection("settings", route).Update)
		}

		// The site's collections, each at its route in its section: data, settings, presets or logs
		for _, section := range httputils.SiteSections {
			routes := store.Section(section)
			// The data and presets are in the site's DB, so a write adding to them is refused while it is far over its
			// storage. The settings and logs are in the control and logs DBs, so a site over it can still be managed.
			writes := r.With()
			if section == "data" || section == "presets" {
				writes = r.With(pipeline.Some("site.signed_in", "refuse_writes_over_storage", httputils.RefuseWritesOverStorage))
			}
			r.Get("/"+section+"/{collection}", routes.Search)
			r.Get("/"+section+"/{collection}/events", routes.Events)
			r.Get("/"+section+"/{collection}/new", routes.New)
			r.Get("/"+section+"/{collection}/{id}", routes.Get)
			writes.Post("/"+section+"/{collection}", routes.Create)
			writes.Post("/"+section+"/{collection}/{id}", routes.Update)
			r.Delete("/"+section+"/{collection}/{id}", routes.Delete)
		}

		// Actions
		r.Get("/data/event-groups/choices", sitecollections.EventGroupChoicesHandler)
		r.Get("/data/event-groups/new", sitecollections.EventGroupNewHandler)
		r.Post("/settings/connectors/{id}/backfill", sitecollections.BackfillHandler)
		r.Get("/settings/push-devices", sitecollections.PushDevicesHandler)
		r.Get("/settings/account", sitelogin.GETAccount(controlDB))
		r.Post("/settings/account/email", sitecollections.SaveSiteEmailHandler)
		r.Delete("/settings/account/email", sitecollections.RemoveSiteEmailHandler)
		r.Post("/settings/account/passkeys/begin", sitelogin.POSTAccountPasskeyBegin(controlDB, config))
		r.Post("/settings/account/passkeys/finish", sitelogin.POSTAccountPasskeyFinish(controlDB, config))
		r.Delete("/settings/account/passkeys/{id}", sitelogin.DELETEAccountPasskey(controlDB))
		r.Post("/settings/push-registrations/{id}/test", sitecollections.PushTestHandler)
		r.Get("/settings/identities/new", sitecollections.IdentityNewHandler)
		r.Post("/settings/identities/{id}/password", sitecollections.ResetIdentityPasswordHandler)
		r.Post("/settings/identities/{id}/totp", sitecollections.ResetIdentityTOTPHandler)
		r.Get("/usage", sitecollections.UsageHandler)
		// The doses and carbs with no reason, and the reason a person gives one
		r.Get("/data/review", sitecollections.ReviewHandler)
		r.Post("/data/review/{kind}/{id}", sitecollections.ReviewReasonHandler)
		// What the site keeps of its old days, to look at only
		// Snoozing one of the identity's alarms for a length it chooses
		r.Post("/data/alarms/{id}/snooze", sitecollections.SnoozeAlarmHandler)
		// What happened to each identity's alarms, to look at only
		r.Get("/data/alarm-events", sitecollections.AlarmEventsHandler)
		// The workflows of the site, and the steps of each one, to look at only
		r.Get("/data/workflows", sitecollections.WorkflowsHandler)
		r.Get("/data/workflows/{id}", sitecollections.WorkflowHandler)
		r.Get("/cold-storage", sitecollections.ColdStorageHandler)
		r.Get("/cold-storage/{kind}/{date}", sitecollections.ColdStorageDayHandler)
		// Cold Storage was Cold Days, under Usage: its old addresses go to it
		r.Get("/usage/cold-days", http.RedirectHandler("/cold-storage", http.StatusMovedPermanently).ServeHTTP)
		r.Get("/usage/cold-days/{kind}/{date}", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/cold-storage/"+url.PathEscape(chi.URLParam(r, "kind"))+"/"+url.PathEscape(chi.URLParam(r, "date")), http.StatusMovedPermanently)
		})
		r.Get("/usage/download", sitecollections.DownloadDataHandler)
		r.Post("/settings/site/delete", sitecollections.DeleteSiteHandler)
		r.Post("/logout", sitelogin.POSTLogoutHandler(config))
		// An address with no route, as /data or /account, shows a signed in person the site's Not found page too
		r.NotFound(sitecollections.NotFoundHandler)
	})

	// A site's host serves no /api/v1 yet. Its v1 endpoints mount here, at /api/v1, as the public host's do in
	// server/public_router.go: each one the handler of an unversioned path above, behind its group's middleware.
	return r
}

// clinicianReportOnly keeps a clinician to the printable report, its home page: it can sign out, any other page opens the
// report instead, and anything else is forbidden
func clinicianReportOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		siteContext := httputils.GetSiteContext(r.Context())
		if siteContext == nil || siteContext.IdentityModel == nil || !can.IdentityOnlySeeReport(siteContext.IdentityModel.Role) {
			next.ServeHTTP(w, r)
			return
		}
		switch {
		case r.Method == http.MethodGet && (r.URL.Path == "/" || r.URL.Path == "/reports/print"):
			sitecollections.PrintReportHandler(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/logout":
			next.ServeHTTP(w, r)
		case r.Method == http.MethodGet && httputils.GetAcceptType(r) == httputils.AcceptTypeHTML:
			http.Redirect(w, r, "/", http.StatusSeeOther)
		default:
			apiutils.ErrForbidden.Write(httputils.GetAcceptType(r), w)
		}
	})
}
