package server

import (
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/server/assets/static"
	"nighttroop.t1d.nz/utils/pipeline"

	"nighttroop.t1d.nz/server/controlapi"
	"nighttroop.t1d.nz/server/controlapi/controlcollections"
	"nighttroop.t1d.nz/server/publicapi"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/httputils"
)

func NewControlRouter(controlDB *db.ControlDB, config *config.ServerConfig) chi.Router {
	r := chi.NewRouter()
	store := controlcollections.NewControlStore()
	r.Use(pipeline.Of("control", httputils.StandardSteps(config, controlDB), "control.signed_in")...)
	// Signing in and recovering are limited to the server's ALLOWED_COUNTRIES
	countries := pipeline.Some("control", "allowed_countries", httputils.AllowedCountriesMiddleware(config))

	static.AddStaticRoutes(r)

	r.Get("/login", controlapi.GETLoginPageHandler(config))
	publicapi.FooterRoutes(r, config)

	r.With(countries).Post("/login", controlapi.POSTLogin(controlDB, config))
	// A control admin's passkey signs it in on its own; it adds them on its Account page
	r.With(countries).Post("/login/passkey/begin", controlapi.POSTPasskeyLoginBegin(config))
	r.With(countries).Post("/login/passkey/finish", controlapi.POSTPasskeyLoginFinish(controlDB, config))
	// The link sent to a control admin's email, which needs no sign in
	r.Get("/account/email/verify", controlapi.GETVerifyAccountEmail(controlDB))
	// An admin who forgot their password is sent a link to their verified email, which gives them a new one
	r.Get("/login/recover", controlapi.GETRecoverPage(config))
	r.With(countries).Post("/login/recover", controlapi.POSTRecover(controlDB, config))
	r.Get("/login/recover/password", controlapi.GETNewPasswordPage(config))
	r.With(countries).Post("/login/recover/password", controlapi.POSTNewPassword(controlDB, config))

	r.Group(func(r chi.Router) {
		// Nothing signed in is kept by the browser or a cache, so Back after a sign out shows no site
		r.Use(pipeline.Of("control.signed_in", pipeline.Steps{"no_store": httputils.NoStore,
			"control_sign_in": controlapi.JWTAuthMiddleware(controlDB, config), "count_routes": httputils.CountRoutes(config.Usage, "control")})...)
		r.Get("/", store.Collection("sites").Search) // The dashboard is the list of sites
		r.Post("/logout", controlapi.POSTLogoutHandler(config))

		// The control plane's collections, each at its route: sites, jobs, job stats and connectors
		store.Routes(r)
		// The workflows of every site and of the server, with a summary of each kind, and the steps of one
		r.Get("/workflows", (&controlcollections.WorkflowsCollection{}).SearchHandler)
		r.Get("/workflows/{id}", (&controlcollections.WorkflowsCollection{}).PageHandler)
		// Only an admin can change the server, its sites, its push credentials and its admins, send a test push, or
		// download or upload a DB, not a read only identity
		admin := r.With(pipeline.Some("control.signed_in", "admin_only", controlcollections.AdminOnly))
		// The emails the server last sent, as Resend has them, and for an admin the whole address of one
		r.Get("/sent-emails", controlapi.SentEmailsHandler)
		admin.Get("/sent-emails/{id}/address", controlapi.SentEmailAddressHandler)
		// One of the pre-built emails, to the site's verified email
		admin.Post("/sites/{id}/email", controlapi.SendSiteEmailHandler)
		admin.Post("/sites", (&controlcollections.SitesCollection{}).CreateHandler)
		admin.Post("/settings", (&controlcollections.SitesCollection{}).SettingsHandler)
		admin.Post("/sites/{id}/control-settings", (&controlcollections.SitesCollection{}).ControlSettingsHandler)
		admin.Post("/sites/{id}/control-settings/confirm", (&controlcollections.SitesCollection{}).ConfirmControlSettingsHandler)
		admin.Post("/sites/{id}/package", (&controlcollections.SitesCollection{}).PackageHandler)
		admin.Post("/sites/{id}/new-empty-db", (&controlcollections.SitesCollection{}).NewEmptyDBHandler)
		admin.Post("/sites/{id}/restore-version", (&controlcollections.SitesCollection{}).RestoreVersionHandler)
		admin.Get("/sites/{id}/db", (&controlcollections.SitesCollection{}).DownloadDBHandler)
		admin.Post("/sites/{id}/db", (&controlcollections.SitesCollection{}).UploadDBHandler)
		r.Get("/sites/{id}/identities", (&controlcollections.SitesCollection{}).IdentitiesHandler)
		// A SugarQL rule asked of a site's data, with how it was answered: only an admin, as it reads the site's data
		admin.Get("/sites/{id}/sugarql", (&controlcollections.SitesCollection{}).SugarQLHandler)
		admin.Post("/sites/{id}/identities/{identity}/password", (&controlcollections.SitesCollection{}).ResetPasswordHandler)
		admin.Post("/sites/{id}/identities/{identity}/totp", (&controlcollections.SitesCollection{}).ResetTOTPHandler)
		admin.Post("/sites/{id}/identities/{identity}/assume", (&controlcollections.SitesCollection{}).AssumeHandler(config))
		r.Get("/account", controlapi.GETAccount(controlDB))
		r.Post("/account/passkeys/begin", controlapi.POSTAccountPasskeyBegin(controlDB, config))
		r.Post("/account/passkeys/finish", controlapi.POSTAccountPasskeyFinish(controlDB, config))
		r.Delete("/account/passkeys/{id}", controlapi.DELETEAccountPasskey(controlDB))
		r.Post("/account/email", controlapi.POSTAccountEmail(controlDB, config))
		r.Delete("/account/email", controlapi.DELETEAccountEmail(controlDB, config))
		r.Get("/usage", controlapi.UsageHandler)
		r.Get("/connectors/shared-hosts", (&controlcollections.ConnectorsCollection{}).SharedHostsHandler)
		r.Get("/rate-limits", controlapi.RateLimitsHandler)
		admin.Post("/rate-limits", controlapi.SetRateLimitsHandler)
		// The generations of keys the server has, one of which an admin promotes to the primary
		r.Get("/keys", controlapi.KeysHandler)
		admin.Post("/keys/{name}/promote", controlapi.PromoteKeySetHandler)
		admin.Post("/keys/migrate/control", controlapi.MigrateSecretsHandler(db.MigrateControl))
		admin.Post("/keys/migrate/sites", controlapi.MigrateSecretsHandler(db.MigrateSites))
		admin.Post("/keys/migrate/sites/{id}", controlapi.MigrateSecretsHandler(db.MigrateSite))
		r.Get("/push-devices", controlapi.PushDevicesHandler)
		admin.Get(httputils.ControlLogsDBPath, controlapi.LogsDBHandler)
		admin.Post("/push-devices/{id}/test", controlapi.PushTestHandler)
		admin.Get("/push-credentials/new", (&controlcollections.PushCredentialsCollection{}).NewHandler)
		admin.Post("/push-credentials", (&controlcollections.PushCredentialsCollection{}).CreateHandler)
		admin.Delete("/push-credentials/{id}", (&controlcollections.PushCredentialsCollection{}).DeleteHandler)
		// Control's admins, which an admin manages, never itself
		// Messages sites show at the top of their pages, which an admin adds and deletes
		r.Get("/notices", controlapi.NoticesHandler)
		admin.Post("/notices", controlapi.CreateNoticeHandler)
		admin.Delete("/notices/{id}", controlapi.DeleteNoticeHandler)
		r.Get("/admins", controlapi.ControlAdminsHandler)
		admin.Post("/admins", controlapi.CreateControlAdminHandler)
		admin.Post("/admins/{id}/role", controlapi.SetControlAdminRoleHandler)
		admin.Post("/admins/{id}/password", controlapi.ResetControlAdminPasswordHandler)
		admin.Post("/admins/{id}/totp", controlapi.ResetControlAdminTOTPHandler)
		admin.Delete("/admins/{id}", controlapi.DeleteControlAdminHandler)
		admin.Post("/admins/test-page", controlapi.TestPageHandler)
		// Go's profiles (/debug/pprof/) and runtime stats (/debug/vars), to see where the server's memory and CPU go. A
		// CPU profile or trace must take under the 30 seconds a request has, e.g. ?seconds=20
		admin.Mount("/debug", middleware.Profiler())

		// Not here yet: a site's API use per device and DB table sizes
	})
	return r
}
