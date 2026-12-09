package sitecollections

import (
	"context"
	"log/slog"
	"net/http"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/server/components/site_templ/site_reports_templ"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/display"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/i18n"
)

// ReportLinkHandler is the printable report a clinician's report link opens, with no sign in: the link's token says
// the site and the clinician. It works until the clinician's credentials change, or the clinician is disabled or
// deleted, and nothing is kept in the browser, so the link is all there is to it.
func ReportLinkHandler(w http.ResponseWriter, r *http.Request) {
	siteContext := httputils.GetSiteContext(r.Context())
	// The link's token is not sent on to another site, and the report is not kept by the browser or a search engine
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex")
	name, issuedAtMs, err := siteContext.Config.Security.VerifyReportJWTToken(r.URL.Query().Get("token"), siteContext.SiteID)
	var identity *controldb.SiteIdentity
	if err == nil {
		identity, err = httputils.GetSiteIdentity(r.Context(), siteContext.SiteID, name, consts.IdentityRoleClinician)
	}
	if err == nil {
		err = httputils.CheckIssuedAfterCredentialsChanged(identity, issuedAtMs)
	}
	if err != nil {
		slog.WarnContext(r.Context(), "Refused a report link", "error", err)
		http.Error(w, i18n.T(r.Context(), "errors.identities.report_link"), http.StatusUnauthorized)
		return
	}
	ctx := httputils.SetIdentityModelInSiteContext(r.Context(), identity)
	own := httputils.GetSiteContext(ctx).GetOwnSettings()
	ctx = i18n.WithLanguages(ctx, own.GetLanguage(), r.Header.Get("Accept-Language"))
	ctx = display.WithNumberFormat(ctx, own.GetNumberFormat())
	opened := &httputils.StatusResponseWriter{ResponseWriter: w, Status: http.StatusOK}
	PrintReportHandler(opened, r.WithContext(site_reports_templ.ByLink(ctx)))
	// Only a report that opened is an event, so the requests the site's report limit refuses cannot fill its events.
	// A client that goes away once it has the report does not stop its event.
	if opened.Status == http.StatusOK {
		siteContext.ControlDB.Logs.SignedInEvent(context.WithoutCancel(r.Context()), siteContext.SiteID, identity.Name, siteContext.Config.GeoIP.Locate(siteContext.IPAddress))
	}
}
