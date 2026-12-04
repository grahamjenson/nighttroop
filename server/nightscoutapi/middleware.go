package nightscoutapi

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/server/nightscoutapi/nsutils"
	"nighttroop.t1d.nz/utils/aslog"
	"nighttroop.t1d.nz/utils/can"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/security"
)

// See docs/nightscout_api.md#authentication
func NightscoutAuthMiddleware(controlDB *db.ControlDB, cfg *config.ServerConfig) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()

			// An IP out of its unauthenticated budget is refused before its token is checked, which can cost a bcrypt
			if httputils.SiteUnauthSpent(cfg, r) {
				w.WriteHeader(http.StatusTooManyRequests)
				aslog.Refuse(ctx, http.StatusTooManyRequests, "", "Site unauthenticated rate limit exceeded")
				return
			}

			identityModel, keepGoing, err := tryAuthWithJWTToken(cfg, r)
			if err == nil {

				ctx = httputils.SetIdentityModelInSiteContext(ctx, identityModel)

				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}

			// If the JWT token is present but incorrect we need to stop
			if !keepGoing {
				aslog.Refuse(r.Context(), http.StatusUnauthorized, "", "JWT Auth Failed for Nightscout API", "error", err.Error())
				// A failed auth spends the IP's budget on the site, as an authenticated request does not
				httputils.SiteUnauthWithinRateLimit(cfg, r)
				http.Error(w, "Unauthorized: Invalid JWT token", http.StatusUnauthorized)
				return
			}

			// Last Chance
			identityModel, err = tryAuthWithLegacyToken(cfg, r)
			if err == nil {
				// A JWT is got with a token, so this is where each client authenticates
				httputils.RecordAuthClient(r, identityModel)
				ctx = httputils.SetIdentityModelInSiteContext(ctx, identityModel)
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}

			aslog.Refuse(r.Context(), http.StatusUnauthorized, "", "JWT and Legacy Token Auth Failed for Nightscout API", "error", err.Error())
			httputils.SiteUnauthWithinRateLimit(cfg, r)
			// In JSON, as every other error is and as Nightscout's 401 is
			nsutils.WriteError(w, nsutils.ErrMissingCredentials)
		})
	}
}

// Try get the Auth Header
// Then try get the cookie
const BearerPrefix = "bearer "

func tryAuthWithJWTToken(config *config.ServerConfig, r *http.Request) (*controldb.SiteIdentity, bool, error) {
	authHeader := r.Header.Get("Authorization")
	hasBearer := strings.HasPrefix(strings.ToLower(authHeader), strings.ToLower(BearerPrefix))
	if hasBearer {
		identity, err := jwtIdentity(config, r.Context(), authHeader[len(BearerPrefix):])
		return identity, false, err
	}

	if authHeader != "" {
		return nil, false, fmt.Errorf("Auth Header exists but is not Bearer token")
	}

	return nil, true, fmt.Errorf("No JWT token found")
}

func tryAuthWithLegacyToken(config *config.ServerConfig, r *http.Request) (*controldb.SiteIdentity, error) {

	// We first try to get the token, then the secret param, both equal in Nighttroop
	tokenParam := r.URL.Query().Get("token")
	if tokenParam == "" {
		tokenParam = chi.URLParam(r, "token")
		if tokenParam == "" {
			tokenParam = r.URL.Query().Get("secret")
			if tokenParam == "" {
				// get api-secret header
				tokenParam = r.Header.Get("api-secret")
			}
		}
	}

	return legacyTokenIdentity(config, r.Context(), tokenParam)
}

// jwtIdentity is the site identity a JWT is for
func jwtIdentity(config *config.ServerConfig, ctx context.Context, jwttokenStr string) (*controldb.SiteIdentity, error) {
	return httputils.GetJWTSiteIdentity(ctx, config, jwttokenStr)
}

// tokenSHA1Identity is the site's identity whose Nightscout token has the SHA1, if it can use a token
func tokenSHA1Identity(ctx context.Context, siteContext *httputils.SiteContext, tokenSHA1 string) (*controldb.SiteIdentity, error) {
	identity, err := siteContext.ControlDB.Queries.GetSiteIdentityByTokenDigest(ctx, controldb.GetSiteIdentityByTokenDigestParams{
		SiteID: siteContext.SiteID, Digest: new(security.NightscoutTokenDigest(tokenSHA1))})
	if err != nil || !identity.Enabled || !can.IdentityUseNightscoutToken(identity.Role, identity.TotpSecretEnc != "") {
		return nil, fmt.Errorf("no identity that can use a token has one with this SHA1: %v", err)
	}
	return identity, nil
}

// legacyTokenIdentity is the site identity a Nightscout token (or API secret) is for
// See docs/nightscout_api.md#the-token
func legacyTokenIdentity(config *config.ServerConfig, ctx context.Context, tokenParam string) (*controldb.SiteIdentity, error) {
	if tokenParam == "" {
		return nil, fmt.Errorf("no token provided")
	}

	siteContext := httputils.GetSiteContext(ctx)

	// xDrip+ sends the SHA1 of the token, 40 hex digits, as Nightscout clients send their API secret
	if len(tokenParam) == 40 {
		return tokenSHA1Identity(ctx, siteContext, tokenParam)
	}

	tokenParamSubdomain, tokenParamName, tokenRole, tokenParamPassword, err := config.Security.SplitNightscoutTokenForIdentity(tokenParam)
	if err != nil {
		// A token an app has kept since before its key left KEY_SETS no longer decrypts, so it is found by its SHA1,
		// as xDrip+'s is: a key roll never takes an app's token away
		return tokenSHA1Identity(ctx, siteContext, security.NightscoutTokenSHA1(tokenParam))
	}

	if tokenParamSubdomain != siteContext.SiteID {
		return nil, fmt.Errorf("token subdomain does not match user context subdomain")
	}

	// Each refusal below checks a password, so it takes as long as a wrong one and its time does not tell whether the
	// name exists on the site, or is an admin or has TOTP. Each is checked once for the cache's time, as a token that
	// works is: a token that stopped working, sent on every request, would else cost a bcrypt each time
	identity, err := httputils.GetSiteIdentity(ctx, tokenParamSubdomain, tokenParamName, consts.IdentityRole(tokenRole))
	if err != nil {
		config.Security.VerifyNoOnesPasswordWithCache(tokenParamPassword)
		return nil, fmt.Errorf("identity not found: %w", err)
	}

	if !can.IdentityUseNightscoutToken(identity.Role, identity.TotpSecretEnc != "") {
		config.Security.VerifyNoOnesPasswordWithCache(tokenParamPassword)
		return nil, fmt.Errorf("legacy token cannot be used for admin identities or identities with TOTP enabled")
	}

	if !config.Security.VerifyPasswordWithCache(tokenParamPassword, identity.PasswordHash) {
		return nil, fmt.Errorf("invalid password")
	}

	return identity, nil
}
