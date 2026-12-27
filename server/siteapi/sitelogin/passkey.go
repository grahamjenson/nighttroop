package sitelogin

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/server/components/site_templ/site_settings_templ"
	"nighttroop.t1d.nz/server/siteapi/sitecollections"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/can"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/i18n"
)

// passkeyUser is an identity as WebAuthn sees it: named by its identity name, as admin, never the person's, with a user
// handle made from its site and ID, so the authenticator is told nothing about who the person is
type passkeyUser struct {
	identity    *controldb.SiteIdentity
	credentials []webauthn.Credential
}

func (u passkeyUser) WebAuthnID() []byte {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s:%d", u.identity.SiteID, u.identity.ID))
	return sum[:]
}
func (u passkeyUser) WebAuthnName() string                       { return u.identity.Name }
func (u passkeyUser) WebAuthnDisplayName() string                { return u.identity.Name }
func (u passkeyUser) WebAuthnCredentials() []webauthn.Credential { return u.credentials }

// relyingParty is WebAuthn for the site or control at origin, its passkeys bound to that address so each works only there
func relyingParty(origin string) (*webauthn.WebAuthn, error) {
	site, err := url.Parse(origin)
	if err != nil {
		return nil, err
	}
	return webauthn.New(&webauthn.Config{RPID: site.Hostname(), RPDisplayName: "Nighttroop", RPOrigins: []string{site.Scheme + "://" + site.Host}})
}

// passkeyUserFor is the identity with its passkeys
func passkeyUserFor(r *http.Request, controlDB *db.ControlDB, identity *controldb.SiteIdentity) (passkeyUser, error) {
	user := passkeyUser{identity: identity}
	rows, err := controlDB.Queries.ListSiteIdentityPasskeys(r.Context(), controldb.ListSiteIdentityPasskeysParams{SiteID: identity.SiteID, IdentityID: identity.ID})
	for _, row := range rows {
		credential, err := PasskeyCredential(row.CredentialJson)
		if err != nil {
			return user, err
		}
		user.credentials = append(user.credentials, credential)
	}
	return user, err
}

// PasskeyCredential is a kept passkey, as a sign in checks it. A warning that it was copied, kept before sign ins with
// one were refused, is not kept: each sign in is checked on its own.
func PasskeyCredential(kept string) (webauthn.Credential, error) {
	var credential webauthn.Credential
	err := json.Unmarshal([]byte(kept), &credential)
	credential.Authenticator.CloneWarning = false
	return credential, err
}

// errPasskeyCopied refuses a passkey whose sign count did not go up since its last sign in
var errPasskeyCopied = errors.New("the passkey's sign count did not go up, so its key may be copied")

// FinishPasskeyLogin finishes signing in with a passkey, as rp.FinishDiscoverableLogin does. It refuses a passkey that
// counts its sign ins, as a security key does, whose count did not go up: a copy of its key, made by malware or taken
// from the device, would answer so. A passkey that counts nothing, as a synced one, always sends 0, and is not refused.
func FinishPasskeyLogin(rp *webauthn.WebAuthn, user webauthn.DiscoverableUserHandler, session webauthn.SessionData, r *http.Request) (*webauthn.Credential, error) {
	credential, err := rp.FinishDiscoverableLogin(user, session, r)
	if err == nil && credential.Authenticator.CloneWarning {
		return nil, errPasskeyCopied
	}
	return credential, err
}

// MaxPasskeys is how many passkeys an identity may have, one a device or password manager, so none fills the table
const MaxPasskeys = 10

var (
	// ErrMostPasskeys refuses adding a passkey to an identity that has the most it may
	ErrMostPasskeys = fmt.Errorf("you have %d passkeys, the most you can add; remove one first", MaxPasskeys)
	errNotOnWebsite = errors.New("only an identity that signs in to the website has passkeys")
)

// accountUser is the signed in identity, one that signs in to the website, with its passkeys, refused when adding one
// more than the most it may have
func accountUser(r *http.Request, controlDB *db.ControlDB, adding bool) (passkeyUser, error) {
	identity := httputils.GetSiteContext(r.Context()).IdentityModel
	if identity == nil || !can.IdentityLoginToWebsite(identity.Role) {
		return passkeyUser{}, errNotOnWebsite
	}
	user, err := passkeyUserFor(r, controlDB, identity)
	if err == nil && adding && len(user.credentials) >= MaxPasskeys {
		err = ErrMostPasskeys
	}
	return user, err
}

// GETAccount is the signed in identity's My Account page: who it is signed in as, and its passkeys to add and remove,
// and for an admin its site's storage
func GETAccount(controlDB *db.ControlDB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		siteContext := httputils.GetSiteContext(r.Context())
		user, err := accountUser(r, controlDB, false)
		var passkeys []*controldb.Passkey
		if err == nil {
			passkeys, err = controlDB.Queries.ListSiteIdentityPasskeys(r.Context(), controldb.ListSiteIdentityPasskeysParams{SiteID: siteContext.SiteID, IdentityID: user.identity.ID})
		}
		if err != nil {
			slog.InfoContext(r.Context(), "My Account refused", "error", err)
			http.Error(w, "Only a user who signs in to the website has an account page", http.StatusForbidden)
			return
		}
		sitecollections.WriteResponse(w, r, siteContext, http.StatusOK, passkeys, site_settings_templ.MyAccount(user.identity.Name, site_settings_templ.RoleLabel(r.Context(), string(user.identity.Role)), passkeys, MaxPasskeys, "/settings/account", true, sitecollections.SiteEmailFor(siteContext)), true)
	}
}

// POSTAccountPasskeyBegin starts adding the signed in identity a passkey
func POSTAccountPasskeyBegin(controlDB *db.ControlDB, cfg *config.ServerConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, err := accountUser(r, controlDB, true)
		if err != nil {
			PasskeyNotAdded(w, r, err)
			return
		}
		beginAdding(w, r, cfg, user)
	}
}

// beginAdding starts adding the identity a passkey, found without a name typed, checked by the person's fingerprint,
// face or PIN, with no attestation (the authenticator's model), and not one it already has
func beginAdding(w http.ResponseWriter, r *http.Request, cfg *config.ServerConfig, user passkeyUser) {
	PasskeyBegin(w, r, cfg, siteOrigin(cfg, r), func(rp *webauthn.WebAuthn) (any, *webauthn.SessionData, error) {
		return rp.BeginRegistration(user, webauthn.WithConveyancePreference(protocol.PreferNoAttestation),
			webauthn.WithExclusions(webauthn.Credentials(user.credentials).CredentialDescriptors()),
			webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{ResidentKey: protocol.ResidentKeyRequirementRequired, UserVerification: protocol.VerificationRequired}))
	})
}

// finishAdding is the identity's new passkey from the browser's answer to beginAdding, kept, never the authenticator's
// model, or an error already written
func finishAdding(w http.ResponseWriter, r *http.Request, cfg *config.ServerConfig, controlDB *db.ControlDB, user passkeyUser) bool {
	rp, session, err := PasskeySession(w, r, cfg, siteOrigin(cfg, r))
	var credential *webauthn.Credential
	if err == nil {
		credential, err = rp.FinishRegistration(user, session, r)
	}
	if err != nil {
		PasskeyError(w, r, http.StatusBadRequest, i18n.T(r.Context(), "common.passkey.not_added"), err)
		return false
	}
	if err := savePasskey(r, controlDB, credential, user.identity.ID, true); err != nil {
		PasskeyError(w, r, http.StatusInternalServerError, i18n.T(r.Context(), "common.passkey.not_kept"), err)
		return false
	}
	slog.InfoContext(r.Context(), "Passkey added", "identity", user.identity.Name)
	return true
}

// POSTAccountPasskeyFinish keeps the signed in identity's new passkey, never the authenticator's model, then My Account
func POSTAccountPasskeyFinish(controlDB *db.ControlDB, cfg *config.ServerConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, err := accountUser(r, controlDB, true)
		if err != nil {
			PasskeyError(w, r, http.StatusBadRequest, i18n.T(r.Context(), "common.passkey.not_added"), err)
			return
		}
		if finishAdding(w, r, cfg, controlDB, user) {
			apiutils.WriteJSON(w, http.StatusOK, map[string]string{"redirect": "/settings/account"})
		}
	}
}

// welcomeAdmin is the new or recovered site's admin, with its passkeys, when this browser was shown the site's
// credentials on its welcome page in the last 15 minutes, and the admin has no passkey yet. The welcome adds only the
// one: its cookie lasts the 15 minutes however often it is sent, so would otherwise add any number, each signing in.
func welcomeAdmin(r *http.Request, controlDB *db.ControlDB, cfg *config.ServerConfig) (passkeyUser, error) {
	siteID := httputils.GetSiteContext(r.Context()).SiteID
	welcomed, err := cfg.Security.WelcomePasskeySite(r)
	if err == nil && welcomed != siteID {
		err = fmt.Errorf("the credentials were shown for another site")
	}
	var identity *controldb.SiteIdentity
	if err == nil {
		identity, err = controlDB.Queries.GetSiteIdentity(r.Context(), controldb.GetSiteIdentityParams{SiteID: siteID, Name: consts.FIRST_ADMIN_NAME})
	}
	if err != nil {
		return passkeyUser{}, err
	}
	user, err := passkeyUserFor(r, controlDB, identity)
	if err == nil && len(user.credentials) > 0 {
		err = fmt.Errorf("the admin already has a passkey, which the welcome adds only one of")
	}
	return user, err
}

// POSTWelcomePasskeyBegin starts adding the new site's admin a passkey from its welcome page, by the browser it showed
// the site's credentials to
func POSTWelcomePasskeyBegin(controlDB *db.ControlDB, cfg *config.ServerConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, err := welcomeAdmin(r, controlDB, cfg)
		if err != nil {
			PasskeyError(w, r, http.StatusForbidden, i18n.T(r.Context(), "common.passkey.welcome_over"), err)
			return
		}
		beginAdding(w, r, cfg, user)
	}
}

// POSTWelcomePasskeyFinish keeps the new site's admin's passkey, then signs the admin in with it, as a passkey sign in
// does; the welcome adds only the one
func POSTWelcomePasskeyFinish(controlDB *db.ControlDB, cfg *config.ServerConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, err := welcomeAdmin(r, controlDB, cfg)
		if err != nil {
			PasskeyError(w, r, http.StatusForbidden, i18n.T(r.Context(), "common.passkey.welcome_over"), err)
			return
		}
		if finishAdding(w, r, cfg, controlDB, user) {
			cfg.Security.ClearWelcomePasskeyCookie(w)
			passkeySignIn(w, r, cfg, user.identity)
		}
	}
}

// DELETEAccountPasskey removes one of the signed in identity's passkeys, as for a lost device, showing My Account again
func DELETEAccountPasskey(controlDB *db.ControlDB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, err := accountUser(r, controlDB, false)
		var id int64
		if err == nil {
			id, err = strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		}
		if err == nil {
			err = controlDB.Queries.DeleteSiteIdentityPasskey(r.Context(), controldb.DeleteSiteIdentityPasskeyParams{SiteID: user.identity.SiteID, IdentityID: user.identity.ID, ID: id})
		}
		if err != nil {
			slog.InfoContext(r.Context(), "Passkey not removed", "error", err)
			http.Error(w, "The passkey could not be removed", http.StatusBadRequest)
			return
		}
		GETAccount(controlDB)(w, r)
	}
}

// POSTPasskeyLoginBegin starts signing in with whichever of the site's passkeys the browser has, checked by the
// person's fingerprint, face or PIN
func POSTPasskeyLoginBegin(cfg *config.ServerConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		PasskeyBegin(w, r, cfg, siteOrigin(cfg, r), func(rp *webauthn.WebAuthn) (any, *webauthn.SessionData, error) {
			return rp.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
		})
	}
}

// POSTPasskeyLoginFinish signs in the enabled identity whose passkey answered, keeping the passkey's new sign count,
// and refuses a passkey whose count did not go up (FinishPasskeyLogin). Attempts are limited by IP, as before signing in nothing else is known.
func POSTPasskeyLoginFinish(controlDB *db.ControlDB, cfg *config.ServerConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		siteID := httputils.GetSiteContext(r.Context()).SiteID
		if allowed, _ := httputils.SiteLoginAttemptsWithinRateLimit(cfg, r, siteID, "passkey"); !allowed {
			PasskeyError(w, r, http.StatusTooManyRequests, i18n.T(r.Context(), "common.passkey.too_many_attempts"), nil)
			return
		}
		var user passkeyUser
		rp, session, err := PasskeySession(w, r, cfg, siteOrigin(cfg, r))
		var credential *webauthn.Credential
		if err == nil {
			credential, err = FinishPasskeyLogin(rp, func(rawID, _ []byte) (webauthn.User, error) {
				passkey, err := controlDB.Queries.GetSiteIdentityPasskey(r.Context(), controldb.GetSiteIdentityPasskeyParams{SiteID: siteID, CredentialID: base64.RawURLEncoding.EncodeToString(rawID)})
				if err != nil {
					return nil, err
				}
				identity, err := controlDB.Queries.GetSiteIdentityByID(r.Context(), controldb.GetSiteIdentityByIDParams{SiteID: siteID, ID: *passkey.IdentityID})
				if err == nil && !identity.Enabled {
					err = fmt.Errorf("identity disabled")
				}
				if err != nil {
					return nil, err
				}
				user, err = passkeyUserFor(r, controlDB, identity)
				return user, err
			}, session, r)
		}
		if err != nil {
			PasskeyError(w, r, http.StatusUnauthorized, i18n.T(r.Context(), "common.passkey.not_signed_in"), err)
			return
		}
		if err := savePasskey(r, controlDB, credential, user.identity.ID, false); err != nil {
			slog.ErrorContext(r.Context(), "Unable to keep a passkey's sign count", "error", err)
		}
		passkeySignIn(w, r, cfg, user.identity)
	}
}

// siteOrigin is the address of the request's site, which its passkeys are bound to
func siteOrigin(cfg *config.ServerConfig, r *http.Request) string {
	return cfg.SiteURL(httputils.GetSiteContext(r.Context()).SiteID)
}

// PasskeyBegin starts a ceremony at origin: its options to the browser, and its session kept, by a cookie, for the finish
func PasskeyBegin(w http.ResponseWriter, r *http.Request, cfg *config.ServerConfig, origin string, begin func(*webauthn.WebAuthn) (any, *webauthn.SessionData, error)) {
	var options any
	var session *webauthn.SessionData
	rp, err := relyingParty(origin)
	if err == nil {
		options, session, err = begin(rp)
	}
	var sessionJSON []byte
	if err == nil {
		sessionJSON, err = json.Marshal(session)
	}
	if err != nil {
		PasskeyError(w, r, http.StatusInternalServerError, i18n.T(r.Context(), "common.passkey.not_asked"), err)
		return
	}
	cfg.Security.SetPasskeySessionCookie(w, passkeyIP(r), sessionJSON)
	apiutils.WriteJSON(w, http.StatusOK, options)
}

// passkeyBodyBytes is the most of a passkey finish's body read. A browser's answer is a few KB, and the body is read
// before anyone is signed in, so a large body cannot make the server decode megabytes of JSON.
const passkeyBodyBytes = 64 << 10

// PasskeySession is the session PasskeyBegin kept, and WebAuthn at origin to finish it with. It limits the body the
// finish reads to passkeyBodyBytes.
func PasskeySession(w http.ResponseWriter, r *http.Request, cfg *config.ServerConfig, origin string) (*webauthn.WebAuthn, webauthn.SessionData, error) {
	r.Body = http.MaxBytesReader(w, r.Body, passkeyBodyBytes)
	var session webauthn.SessionData
	rp, err := relyingParty(origin)
	if err != nil {
		return nil, session, err
	}
	sessionJSON, err := cfg.Security.PasskeySession(w, r, passkeyIP(r))
	if err == nil {
		err = json.Unmarshal(sessionJSON, &session)
	}
	return rp, session, err
}

// passkeyIP is the request's IP, as the rate limiters count it, which keeps its passkey ceremonies apart from others'
func passkeyIP(r *http.Request) string {
	return config.IPKey(httputils.GetIPFromHTTPContext(r.Context()))
}

// PasskeyJSON is what is kept of a passkey, never the authenticator's model or attestation
func PasskeyJSON(credential *webauthn.Credential) ([]byte, error) {
	credential.Authenticator.AAGUID, credential.Attestation = nil, webauthn.CredentialAttestation{}
	return json.Marshal(credential)
}

// savePasskey keeps a site identity's new passkey, or a used one's new sign count
func savePasskey(r *http.Request, controlDB *db.ControlDB, credential *webauthn.Credential, identityID int64, isNew bool) error {
	credentialJSON, err := PasskeyJSON(credential)
	if err != nil {
		return err
	}
	siteID, credentialID := httputils.GetSiteContext(r.Context()).SiteID, base64.RawURLEncoding.EncodeToString(credential.ID)
	if isNew {
		return controlDB.Queries.CreateSiteIdentityPasskey(r.Context(), controldb.CreateSiteIdentityPasskeyParams{SiteID: siteID, IdentityID: identityID, CredentialID: credentialID, CredentialJson: string(credentialJSON)})
	}
	return controlDB.Queries.UpdateSiteIdentityPasskeyUsed(r.Context(), controldb.UpdateSiteIdentityPasskeyUsedParams{SiteID: siteID, CredentialID: credentialID, CredentialJson: string(credentialJSON)})
}

// passkeySignIn signs the identity in as a password and TOTP do; a passkey is already two factors, the device and the
// person's fingerprint, face or PIN, so it is enough on its own
func passkeySignIn(w http.ResponseWriter, r *http.Request, cfg *config.ServerConfig, identity *controldb.SiteIdentity) {
	if !can.IdentityLoginToWebsite(identity.Role) {
		PasskeyError(w, r, http.StatusForbidden, i18n.T(r.Context(), "common.passkey.not_on_website"), nil)
		return
	}
	if err := signIn(w, r, cfg, identity, "passkey"); err != nil {
		PasskeyError(w, r, http.StatusInternalServerError, i18n.T(r.Context(), "common.passkey.sign_in_failed"), err)
		return
	}
	apiutils.WriteJSON(w, http.StatusOK, map[string]string{"redirect": "/"})
}

// PasskeyError tells the page's script why a passkey did not work, in the request's language, logging what went wrong
func PasskeyError(w http.ResponseWriter, r *http.Request, status int, message string, err error) {
	slog.InfoContext(r.Context(), "Passkey failed", "message", message, "error", err)
	apiutils.WriteJSON(w, status, map[string]string{"error": message})
}

// PasskeyNotAdded tells the page's script why a passkey cannot be added: the identity cannot have one, or has the
// most it may
func PasskeyNotAdded(w http.ResponseWriter, r *http.Request, err error) {
	message := i18n.T(r.Context(), "common.passkey.cannot_add")
	switch {
	case errors.Is(err, ErrMostPasskeys):
		message = i18n.T(r.Context(), "common.passkey.most", i18n.Data{"Max": MaxPasskeys})
	case errors.Is(err, errNotOnWebsite):
		message = i18n.T(r.Context(), "common.passkey.website_only")
	}
	PasskeyError(w, r, http.StatusForbidden, message, err)
}
