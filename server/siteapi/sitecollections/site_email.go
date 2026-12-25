package sitecollections

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/server/components/site_templ/site_settings_templ"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/can"
	"nighttroop.t1d.nz/utils/emaillink"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/i18n"
	sendmail "nighttroop.t1d.nz/utils/mail"
	"nighttroop.t1d.nz/utils/metrics"
	"nighttroop.t1d.nz/utils/security"
)

// A site's admin may give the site an email, to be told about the site by. It is theirs once they open the link sent
// to it, which works for a day. Each site is sent one an hour. The link is the site's email link workflow
// (utils/emaillink), so it works after the server starts again.
const emailLinkLasts, emailLinkEvery = 24 * time.Hour, time.Hour

// siteEmailOf is what the link of a site's email is of
func siteEmailOf(siteContext *httputils.SiteContext) db.WorkflowOf {
	return db.WorkflowOf{SiteID: siteContext.SiteID, Subject: emaillink.SiteEmail}
}

// SiteEmailFor is the site's email as its admin's My Account page shows it, or nil when the page has no email card:
// the server sends no email, or the identity is not an admin
func SiteEmailFor(siteContext *httputils.SiteContext) *site_settings_templ.SiteEmail {
	if !siteContext.Config.EmailWorking() || siteContext.IdentityModel == nil || !can.IdentityAdministerSite(siteContext.IdentityModel.Role) {
		return nil
	}
	shown := &site_settings_templ.SiteEmail{}
	if site := siteContext.SiteModel; site != nil && site.EmailEnc != nil {
		email, err := siteContext.Config.Security.DecryptFor(security.PurposeSiteEmail, siteContext.SiteID, *site.EmailEnc)
		if err != nil {
			slog.Error("cannot read a site's email", "site_id", siteContext.SiteID, "error", err)
			return shown
		}
		shown.Email, shown.Verified = email, emaillink.Verified(site.EmailEnc, site.EmailVerifiedAt)
	}
	return shown
}

// emailAdmin is the context of a request to change the site's email, or nil after refusing it: only an admin may, and
// only where the server sends email
func emailAdmin(w http.ResponseWriter, r *http.Request) *httputils.SiteContext {
	siteContext := httputils.GetSiteContext(r.Context())
	switch {
	case siteContext.IdentityModel == nil || !can.IdentityAdministerSite(siteContext.IdentityModel.Role):
		writeError(w, r, siteContext.AcceptType, apiutils.ErrForbidden)
	case !siteContext.Config.EmailWorking():
		writeError(w, r, siteContext.AcceptType, apiutils.ErrConstraintCheckFailedWithHint(i18n.NewError("errors.site.email_off")))
	default:
		return siteContext
	}
	return nil
}

// SaveSiteEmailHandler keeps the email sent as the site's, not yet verified, and sends it a link that verifies it.
// A site is sent one link an hour.
func SaveSiteEmailHandler(w http.ResponseWriter, r *http.Request) {
	siteContext := emailAdmin(w, r)
	if siteContext == nil {
		return
	}
	form, herr := apiutils.ExtractModelFromRequest[struct {
		Email string `json:"email"`
	}](siteContext.ContentType, r)
	if herr != nil {
		writeError(w, r, siteContext.AcceptType, herr)
		return
	}
	email := strings.TrimSpace(form.Email)
	if !sendmail.Address(email) {
		writeError(w, r, siteContext.AcceptType, apiutils.ErrBadBodyWithHint(i18n.NewError("errors.site.email_bad")))
		return
	}

	// Every site's emails share the server's limit, as anyone can make many sites. Only an email that is started spends
	// it, so a save refused by the site's own hour does not; one refused is given back at the time it was reserved.
	now := time.Now()
	limit := siteContext.Config.RateLimiters.SiteEmailLimiter.ReserveN(now, 1)
	if wait := limit.DelayFrom(now); !limit.OK() || wait > 0 {
		limit.CancelAt(now)
		metrics.RateLimited()
		writeError(w, r, siteContext.AcceptType, apiutils.ErrRateLimitExceeded(int(wait.Seconds())+1))
		return
	}

	// The link is started before the email is kept and sent, so requests at once keep and send one email
	of, controlDB := siteEmailOf(siteContext), siteContext.ControlDB
	emailEnc, err := siteContext.Config.Security.EncryptFor(security.PurposeSiteEmail, siteContext.SiteID, email)
	var id string
	var wait time.Duration
	if err == nil {
		id, wait, err = controlDB.StartEmailLink(r.Context(), of, emaillink.New(emailEnc, emailLinkLasts, emailLinkEvery, false))
	}
	if wait > 0 || err != nil {
		limit.CancelAt(now)
	}
	if wait > 0 {
		writeError(w, r, siteContext.AcceptType, apiutils.ErrRateLimitExceeded(int(wait.Seconds())+1))
		return
	}
	if err == nil {
		if err = controlDB.Queries.UpdateSiteEmail(r.Context(), controldb.UpdateSiteEmailParams{ID: siteContext.SiteID, EmailEnc: &emailEnc}); err != nil {
			_ = controlDB.EmailLinkEvent(r.Context(), of, "replaced")
		}
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "cannot keep a site's email", "error", err)
		writeError(w, r, siteContext.AcceptType, apiutils.ErrInternalServerError)
		return
	}
	siteContext.SiteModel.EmailEnc, siteContext.SiteModel.EmailVerifiedAt = &emailEnc, nil

	// A client that goes away does not stop its email, so it cannot drop requests to send emails that do not count
	if err := controlDB.WorkflowRunner.RunWorkflow(context.WithoutCancel(r.Context()), id, time.Now().UnixMilli()); err != nil {
		// The address is not logged. The email stays, not verified, and the link can be sent again at once.
		slog.ErrorContext(r.Context(), "cannot send a site's verification email", "error", err)
		writeError(w, r, siteContext.AcceptType, apiutils.ErrConstraintCheckFailedWithHint(i18n.NewError("errors.site.email_not_sent")))
		return
	}

	shown := &site_settings_templ.SiteEmail{Email: email}
	WriteResponse(w, r, siteContext, http.StatusOK, shown, site_settings_templ.EmailSaved(shown), false)
}

// RemoveSiteEmailHandler takes the site's email away, and the link sent for it no longer works
func RemoveSiteEmailHandler(w http.ResponseWriter, r *http.Request) {
	siteContext := emailAdmin(w, r)
	if siteContext == nil {
		return
	}
	if err := siteContext.ControlDB.Queries.UpdateSiteEmail(r.Context(), controldb.UpdateSiteEmailParams{ID: siteContext.SiteID}); err != nil {
		slog.ErrorContext(r.Context(), "cannot remove a site's email", "error", err)
		writeError(w, r, siteContext.AcceptType, apiutils.ErrInternalServerError)
		return
	}
	// The link goes, but when it was sent stays, so removing an email does not let the site send another at once
	if err := siteContext.ControlDB.EmailLinkEvent(r.Context(), siteEmailOf(siteContext), "removed"); err != nil {
		slog.ErrorContext(r.Context(), "cannot end the link of a site's removed email", "error", err)
	}
	shown := &site_settings_templ.SiteEmail{}
	WriteResponse(w, r, siteContext, http.StatusOK, shown, site_settings_templ.EmailRemoved(shown), false)
}

// VerifySiteEmailHandler is the link sent to a site's email: with the link's key, within a day, it verifies the email
// the link was sent to, once, if it is not verified (emaillink.Emails), and opens My Account. It needs no sign in, as whoever has the link has the email.
func VerifySiteEmailHandler(w http.ResponseWriter, r *http.Request) {
	siteContext := httputils.GetSiteContext(r.Context())
	emailEnc := siteContext.SiteModel.EmailEnc
	valid := emaillink.Emails.Can(emaillink.EmailState(emailEnc, siteContext.SiteModel.EmailVerifiedAt), "verify") == nil &&
		siteContext.ControlDB.TakeEmailLink(r.Context(), siteEmailOf(siteContext), r.URL.Query().Get("key"), emailEnc)
	var verified int64
	var err error
	if valid {
		verified, err = siteContext.ControlDB.Queries.VerifySiteEmail(r.Context(), controldb.VerifySiteEmailParams{ID: siteContext.SiteID, EmailEnc: emailEnc})
	}
	if !valid || err != nil || verified != 1 {
		http.Error(w, i18n.T(r.Context(), "errors.site.email_link"), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/settings/account", http.StatusSeeOther)
}
