package controlapi

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"log/slog"

	"net/http"
	"nighttroop.t1d.nz/utils/aslog"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/server/components/control_templ/control_admins_templ"
	"nighttroop.t1d.nz/server/components/site_templ/site_settings_templ"
	"nighttroop.t1d.nz/server/controlapi/controlcollections"
	"nighttroop.t1d.nz/server/siteapi/sitelogin"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/i18n"
)

// controlUser is a control admin as WebAuthn sees it, with its passkeys: named by its admin name, with a user handle
// made from its ID, so the authenticator is told nothing about who the person is
type controlUser struct {
	identity    *controldb.ControlIdentity
	passkeys    []*controldb.Passkey
	credentials []webauthn.Credential
}

func (u controlUser) WebAuthnID() []byte {
	sum := sha256.Sum256(fmt.Appendf(nil, "control:%d", u.identity.ID))
	return sum[:]
}
func (u controlUser) WebAuthnName() string                       { return u.identity.Name }
func (u controlUser) WebAuthnDisplayName() string                { return u.identity.Name }
func (u controlUser) WebAuthnCredentials() []webauthn.Credential { return u.credentials }

// controlOrigin is the control site's address, which its admins' passkeys are bound to
func controlOrigin(cfg *config.ServerConfig) string {
	return cfg.LinkURL("control")
}

// controlUserFor is the control admin with its passkeys, refused when adding one more than the most it may have
func controlUserFor(r *http.Request, controlDB *db.ControlDB, identity *controldb.ControlIdentity, adding bool) (controlUser, error) {
	user := controlUser{identity: identity, passkeys: []*controldb.Passkey{}}
	rows, err := controlDB.Queries.ListControlPasskeys(r.Context(), controldb.ListControlPasskeysParams{ControlIdentityID: identity.ID})
	for _, row := range rows {
		credential, err := sitelogin.PasskeyCredential(row.CredentialJson)
		if err != nil {
			return user, err
		}
		user.passkeys, user.credentials = append(user.passkeys, row), append(user.credentials, credential)
	}
	if err == nil && adding && len(rows) >= sitelogin.MaxPasskeys {
		err = sitelogin.ErrMostPasskeys
	}
	return user, err
}

// GETAccount is the signed in control admin's Account page: who it is, and its passkeys to add and remove
func GETAccount(controlDB *db.ControlDB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		identity := httputils.GetControlContext(r.Context()).IdentityModel
		user, err := controlUserFor(r, controlDB, identity, false)
		if err != nil {
			slog.ErrorContext(r.Context(), "Unable to list the control admin's passkeys", "error", err)
			controlcollections.WriteError(w, r, httputils.GetAcceptType(r), apiutils.ErrInternalServerError)
			return
		}
		controlcollections.WriteResponse(w, r, httputils.GetAcceptType(r), http.StatusOK, user.passkeys,
			site_settings_templ.MyAccount(identity.Name, control_admins_templ.RoleLabel(r.Context(), identity.Role), user.passkeys, sitelogin.MaxPasskeys, "/account", false, accountEmail(controlDB.ServerConfig, identity)))
	}
}

// POSTAccountPasskeyBegin starts adding the control admin a passkey, on the control site's address, as a site's
// identity adds one: found without a name typed, checked by the person, with no attestation, and not one it has
func POSTAccountPasskeyBegin(controlDB *db.ControlDB, cfg *config.ServerConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, err := controlUserFor(r, controlDB, httputils.GetControlContext(r.Context()).IdentityModel, true)
		if err != nil {
			sitelogin.PasskeyNotAdded(w, r, err)
			return
		}
		sitelogin.PasskeyBegin(w, r, cfg, controlOrigin(cfg), func(rp *webauthn.WebAuthn) (any, *webauthn.SessionData, error) {
			return rp.BeginRegistration(user, webauthn.WithConveyancePreference(protocol.PreferNoAttestation),
				webauthn.WithExclusions(webauthn.Credentials(user.credentials).CredentialDescriptors()),
				webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{ResidentKey: protocol.ResidentKeyRequirementRequired, UserVerification: protocol.VerificationRequired}))
		})
	}
}

// POSTAccountPasskeyFinish keeps the control admin's new passkey, never the authenticator's model, then its Account
func POSTAccountPasskeyFinish(controlDB *db.ControlDB, cfg *config.ServerConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, err := controlUserFor(r, controlDB, httputils.GetControlContext(r.Context()).IdentityModel, true)
		var rp *webauthn.WebAuthn
		var session webauthn.SessionData
		if err == nil {
			rp, session, err = sitelogin.PasskeySession(w, r, cfg, controlOrigin(cfg))
		}
		var credential *webauthn.Credential
		if err == nil {
			credential, err = rp.FinishRegistration(user, session, r)
		}
		var credentialJSON []byte
		if err == nil {
			credentialJSON, err = sitelogin.PasskeyJSON(credential)
		}
		if err == nil {
			err = controlDB.Queries.CreateControlPasskey(r.Context(), controldb.CreateControlPasskeyParams{ControlIdentityID: user.identity.ID,
				CredentialID: base64.RawURLEncoding.EncodeToString(credential.ID), CredentialJson: string(credentialJSON)})
		}
		if err != nil {
			sitelogin.PasskeyError(w, r, http.StatusBadRequest, i18n.T(r.Context(), "common.passkey.not_added"), err)
			return
		}
		apiutils.WriteJSON(w, http.StatusOK, map[string]string{"redirect": "/account"})
	}
}

// DELETEAccountPasskey removes one of the control admin's own passkeys, as for a lost device, showing its Account again
func DELETEAccountPasskey(controlDB *db.ControlDB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err == nil {
			err = controlDB.Queries.DeleteControlPasskey(r.Context(), controldb.DeleteControlPasskeyParams{ControlIdentityID: httputils.GetControlContext(r.Context()).IdentityModel.ID, ID: id})
		}
		if err != nil {
			http.Error(w, "The passkey could not be removed", http.StatusBadRequest)
			return
		}
		GETAccount(controlDB)(w, r)
	}
}

// POSTPasskeyLoginBegin starts signing in to control with whichever of its admins' passkeys the browser has
func POSTPasskeyLoginBegin(cfg *config.ServerConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sitelogin.PasskeyBegin(w, r, cfg, controlOrigin(cfg), func(rp *webauthn.WebAuthn) (any, *webauthn.SessionData, error) {
			return rp.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
		})
	}
}

// POSTPasskeyLoginFinish signs in the control admin whose passkey answered, on its own, as a password and TOTP do,
// keeping the passkey's new sign count, and refuses a passkey whose count did not go up. Attempts are limited by IP, as before signing in nothing else is known.
func POSTPasskeyLoginFinish(controlDB *db.ControlDB, cfg *config.ServerConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if allowed, _ := httputils.ControlLoginAttemptsWithinRateLimit(cfg, r, "passkey"); !allowed {
			sitelogin.PasskeyError(w, r, http.StatusTooManyRequests, i18n.T(r.Context(), "common.passkey.too_many_attempts"), nil)
			return
		}
		var user controlUser
		rp, session, err := sitelogin.PasskeySession(w, r, cfg, controlOrigin(cfg))
		var credential *webauthn.Credential
		if err == nil {
			credential, err = sitelogin.FinishPasskeyLogin(rp, func(rawID, _ []byte) (webauthn.User, error) {
				passkey, err := controlDB.Queries.GetControlPasskey(r.Context(), controldb.GetControlPasskeyParams{CredentialID: base64.RawURLEncoding.EncodeToString(rawID)})
				if err != nil {
					return nil, err
				}
				identity, err := controlDB.Queries.GetControlIdentityByID(r.Context(), controldb.GetControlIdentityByIDParams{ID: *passkey.ControlIdentityID})
				if err == nil {
					user, err = controlUserFor(r, controlDB, identity, false)
				}
				return user, err
			}, session, r)
		}
		from := cfg.GeoIP.Locate(httputils.GetIPFromHTTPContext(r.Context()))
		var credentialJSON []byte
		if err == nil {
			credentialJSON, err = sitelogin.PasskeyJSON(credential)
		}
		if err != nil {
			controlDB.Logs.SignInFailedEvent(r.Context(), "", from)
			sitelogin.PasskeyError(w, r, http.StatusUnauthorized, i18n.T(r.Context(), "common.passkey.not_signed_in"), err)
			return
		}
		if err := controlDB.Queries.UpdateControlPasskeyUsed(r.Context(), controldb.UpdateControlPasskeyUsedParams{CredentialJson: string(credentialJSON), CredentialID: base64.RawURLEncoding.EncodeToString(credential.ID)}); err != nil {
			slog.ErrorContext(r.Context(), "Unable to keep a control passkey's sign count", "error", err)
		}
		token, expiresAt, err := cfg.Security.GenerateControlJWTToken(user.identity.Name, string(user.identity.Role), user.identity.CredentialsChangedAt)
		if err != nil {
			sitelogin.PasskeyError(w, r, http.StatusInternalServerError, i18n.T(r.Context(), "common.passkey.sign_in_failed"), err)
			return
		}
		aslog.AddAttrs(r.Context(), slog.Int64("control_identity_id", user.identity.ID), slog.String("identity_name", user.identity.Name))
		controlDB.Logs.SignedInEvent(r.Context(), "", user.identity.Name, from)
		cfg.Security.SetControlLoginCookie(w, token, expiresAt)
		slog.InfoContext(r.Context(), "Admin logged in with a passkey", "admin", user.identity.Name, "role", user.identity.Role)
		apiutils.WriteJSON(w, http.StatusOK, map[string]string{"redirect": "/"})
	}
}
