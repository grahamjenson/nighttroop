package sitecollections

import (
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/server/components/site_templ/site_reports_templ"
	"nighttroop.t1d.nz/server/components/site_templ/site_settings_templ"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/can"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/display"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/i18n"
	"nighttroop.t1d.nz/utils/mail"
)

// reportLinkEmails are when each site last emailed a report link, by site ID: one each reportLinkEmailEvery, so a site
// cannot be used to send many emails
var reportLinkEmails = mail.NewLinks(0, reportLinkEmailEvery)

const reportLinkEmailEvery = 5 * time.Minute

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
	siteContext.ControlDB.Logs.SignedInEvent(r.Context(), siteContext.SiteID, identity.Name, siteContext.Config.GeoIP.Locate(siteContext.IPAddress))
	ctx := httputils.SetIdentityModelInSiteContext(r.Context(), identity)
	own := httputils.GetSiteContext(ctx).GetOwnSettings()
	ctx = i18n.WithLanguages(ctx, own.GetLanguage(), r.Header.Get("Accept-Language"))
	ctx = display.WithNumberFormat(ctx, own.GetNumberFormat())
	PrintReportHandler(w, r.WithContext(site_reports_templ.ByLink(ctx)))
}

// reportLinkOf is a new report link of the clinician in the URL, and the clinician, for an admin of the site
func reportLinkOf(w http.ResponseWriter, r *http.Request) (*controldb.SiteIdentity, string) {
	siteContext := httputils.GetSiteContext(r.Context())
	if !can.IdentityResetOthersCredentials(siteContext.IdentityModel.Role) {
		writeError(w, r, siteContext.AcceptType, apiutils.ErrForbidden)
		return nil, ""
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	var identity *controldb.SiteIdentity
	if err == nil {
		identity, err = siteContext.ControlDB.Queries.GetSiteIdentityByID(r.Context(), controldb.GetSiteIdentityByIDParams{SiteID: siteContext.SiteID, ID: id})
	}
	if err != nil || identity.Role != consts.IdentityRoleClinician {
		writeError(w, r, siteContext.AcceptType, apiutils.ErrNotFound)
		return nil, ""
	}
	token, err := siteContext.Config.Security.GenerateReportJWTToken(siteContext.SiteID, identity.Name, identity.CredentialsChangedAt)
	if err != nil {
		writeError(w, r, siteContext.AcceptType, apiutils.ErrInternalServerError)
		return nil, ""
	}
	return identity, siteContext.SiteDB.URL() + "/report?token=" + url.QueryEscape(token)
}

// CreateReportLinkHandler is a new report link of a clinician of the site, for an admin to copy or email
func CreateReportLinkHandler(w http.ResponseWriter, r *http.Request) {
	identity, link := reportLinkOf(w, r)
	if identity == nil {
		return
	}
	siteContext := httputils.GetSiteContext(r.Context())
	shown := &site_settings_templ.ReportLink{Identity: identity.Name, IdentityID: identity.ID, Link: link, CanEmail: siteContext.Config.EmailWorking()}
	w.Header().Set("Cache-Control", "no-store")
	WriteResponse(w, r, siteContext, http.StatusOK, shown, site_settings_templ.ReportLinkModal(shown), false)
}

// EmailReportLinkHandler emails a new report link of a clinician of the site to the address an admin gives, which is
// not kept: one a site each reportLinkEmailEvery, where the server sends email
func EmailReportLinkHandler(w http.ResponseWriter, r *http.Request) {
	siteContext := httputils.GetSiteContext(r.Context())
	if !siteContext.Config.EmailWorking() {
		writeError(w, r, siteContext.AcceptType, apiutils.ErrConstraintCheckFailedWithHint(i18n.NewError("errors.control.email_off")))
		return
	}
	form, herr := apiutils.ExtractModelFromRequest[struct {
		Email string `json:"email"`
	}](siteContext.ContentType, r)
	if email := strings.TrimSpace(form.Email); herr == nil && !mail.Address(email) {
		herr = apiutils.ErrBadBodyWithHint(i18n.NewError("errors.site.email_bad"))
	}
	if herr != nil {
		writeError(w, r, siteContext.AcceptType, herr)
		return
	}
	identity, link := reportLinkOf(w, r)
	if identity == nil {
		return
	}
	wait, notSent := reportLinkEmails.Claim(siteContext.SiteID)
	if wait > 0 {
		writeError(w, r, siteContext.AcceptType, apiutils.ErrRateLimitExceeded(int(wait.Seconds())+1))
		return
	}
	err := mail.New(siteContext.Config.ResendAPIKey, siteContext.Config.ResendFrom, siteContext.Config.ResendAPIURL).Send(r.Context(),
		strings.TrimSpace(form.Email), i18n.T(r.Context(), "site.settings.identities.report_link.subject"),
		i18n.T(r.Context(), "site.settings.identities.report_link.text", i18n.Data{"Site": siteContext.SiteDB.URL(), "Link": link}))
	if err != nil {
		// The address is not logged, and another can be sent at once
		notSent()
		slog.ErrorContext(r.Context(), "cannot email a report link", "error", err)
		writeError(w, r, siteContext.AcceptType, apiutils.ErrConstraintCheckFailedWithHint(i18n.NewError("errors.control.email_not_sent")))
		return
	}
	WriteResponse(w, r, siteContext, http.StatusOK, map[string]string{}, site_settings_templ.ReportLinkEmailed(), false)
}
