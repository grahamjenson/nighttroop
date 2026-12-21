package controlapi

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/server/components/site_templ/site_settings_templ"
	"nighttroop.t1d.nz/server/controlapi/controlcollections"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/emaillink"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/i18n"
	"nighttroop.t1d.nz/utils/mail"
	"nighttroop.t1d.nz/utils/security"
)

// A control admin may give an email of their own on their Account page. It is theirs once they open the link sent to
// it, which works for a day. Each admin is sent one an hour, by their ID. The link is the admin's email link workflow
// (utils/emaillink), so it works after the server starts again.
func accountEmailOf(id int64) db.WorkflowOf {
	return db.WorkflowOf{IdentityID: id, Subject: emaillink.ControlEmail}
}

// accountEmail is the admin's email as their Account page shows it, or nil when the page has no email card, as the
// server sends no email
func accountEmail(cfg *config.ServerConfig, identity *controldb.ControlIdentity) *site_settings_templ.SiteEmail {
	if !cfg.EmailWorking() {
		return nil
	}
	shown := &site_settings_templ.SiteEmail{Control: true}
	if identity.EmailEnc != nil {
		email, err := cfg.Security.DecryptFor(security.PurposeControlEmail, "", *identity.EmailEnc)
		if err != nil {
			slog.Error("cannot read a control admin's email", "control_identity_id", identity.ID, "error", err)
			return shown
		}
		shown.Email, shown.Verified = email, emaillink.Verified(identity.EmailEnc, identity.EmailVerifiedAt)
	}
	return shown
}

// POSTAccountEmail keeps the email sent as the admin's, not yet verified, and sends it a link that verifies it
func POSTAccountEmail(controlDB *db.ControlDB, cfg *config.ServerConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		identity, acceptType := httputils.GetControlContext(r.Context()).IdentityModel, httputils.GetAcceptType(r)
		form, herr := apiutils.ExtractModelFromRequest[struct {
			Email string `json:"email"`
		}](httputils.GetContentType(r), r)
		if herr != nil {
			// A body that is empty or not read has no form
			herr.Write(acceptType, w)
			return
		}
		email := strings.TrimSpace(form.Email)
		switch {
		case !cfg.EmailWorking():
			herr = apiutils.ErrConstraintCheckFailedWithHint(i18n.NewError("errors.control.email_off"))
		case !mail.Address(email):
			herr = apiutils.ErrBadBodyWithHint(i18n.NewError("errors.site.email_bad"))
		}
		if herr != nil {
			herr.Write(acceptType, w)
			return
		}
		// The link is started before the email is kept and sent, so requests at once keep and send one email
		of := accountEmailOf(identity.ID)
		emailEnc, err := cfg.Security.EncryptFor(security.PurposeControlEmail, "", email)
		var id string
		var wait time.Duration
		if err == nil {
			id, wait, err = controlDB.StartEmailLink(r.Context(), of, emaillink.New(emailEnc, 24*time.Hour, time.Hour, false))
		}
		if wait > 0 {
			apiutils.ErrRateLimitExceeded(int(wait.Seconds())+1).Write(acceptType, w)
			return
		}
		if err == nil {
			if err = controlDB.Queries.UpdateControlIdentityEmail(r.Context(), controldb.UpdateControlIdentityEmailParams{ID: identity.ID, EmailEnc: &emailEnc}); err != nil {
				_ = controlDB.EmailLinkEvent(r.Context(), of, "replaced")
			}
		}
		if err != nil {
			slog.ErrorContext(r.Context(), "cannot keep a control admin's email", "error", err)
			apiutils.ErrInternalServerError.Write(acceptType, w)
			return
		}
		// A client that goes away does not stop its email, so it cannot drop requests to send emails that do not count
		if err := controlDB.WorkflowRunner.RunWorkflow(context.WithoutCancel(r.Context()), id, time.Now().UnixMilli()); err != nil {
			// The address is not logged. The email stays, not verified, and the link can be sent again at once.
			slog.ErrorContext(r.Context(), "cannot send a control admin's verification email", "error", err)
			apiutils.ErrConstraintCheckFailedWithHint(i18n.NewError("errors.site.email_not_sent")).Write(acceptType, w)
			return
		}
		shown := &site_settings_templ.SiteEmail{Email: email, Control: true}
		controlcollections.WriteResponse(w, r, acceptType, http.StatusOK, shown, site_settings_templ.EmailSaved(shown))
	}
}

// DELETEAccountEmail takes the admin's email away, and the link sent for it no longer works
func DELETEAccountEmail(controlDB *db.ControlDB, cfg *config.ServerConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		identity, acceptType := httputils.GetControlContext(r.Context()).IdentityModel, httputils.GetAcceptType(r)
		if !cfg.EmailWorking() {
			apiutils.ErrConstraintCheckFailedWithHint(i18n.NewError("errors.control.email_off")).Write(acceptType, w)
			return
		}
		if err := controlDB.Queries.UpdateControlIdentityEmail(r.Context(), controldb.UpdateControlIdentityEmailParams{ID: identity.ID}); err != nil {
			slog.ErrorContext(r.Context(), "cannot remove a control admin's email", "error", err)
			apiutils.ErrInternalServerError.Write(acceptType, w)
			return
		}
		if err := controlDB.EmailLinkEvent(r.Context(), accountEmailOf(identity.ID), "removed"); err != nil {
			slog.ErrorContext(r.Context(), "cannot end the link of a control admin's removed email", "error", err)
		}
		shown := &site_settings_templ.SiteEmail{Control: true}
		controlcollections.WriteResponse(w, r, acceptType, http.StatusOK, shown, site_settings_templ.EmailRemoved(shown))
	}
}

// GETVerifyAccountEmail is the link sent to an admin's email: with the link's key, within a day, it verifies the email
// the link was sent to, once, if it is not verified (emaillink.Emails), and opens Account. It needs no sign in, as whoever has the link has the email.
func GETVerifyAccountEmail(controlDB *db.ControlDB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
		var admin *controldb.ControlIdentity
		if err == nil {
			admin, err = controlDB.Queries.GetControlIdentityByID(r.Context(), controldb.GetControlIdentityByIDParams{ID: id})
		}
		valid := err == nil && emaillink.Emails.Can(emaillink.EmailState(admin.EmailEnc, admin.EmailVerifiedAt), "verify") == nil &&
			controlDB.TakeEmailLink(r.Context(), accountEmailOf(id), r.URL.Query().Get("key"), admin.EmailEnc)
		var verified int64
		if valid {
			verified, err = controlDB.Queries.VerifyControlIdentityEmail(r.Context(), controldb.VerifyControlIdentityEmailParams{ID: id, EmailEnc: admin.EmailEnc})
		}
		if err != nil || !valid || verified != 1 {
			http.Error(w, i18n.T(r.Context(), "errors.control.email_link"), http.StatusBadRequest)
			return
		}
		http.Redirect(w, r, "/account", http.StatusSeeOther)
	}
}
