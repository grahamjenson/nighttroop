package security

import (
	"crypto/sha256"
	"fmt"
	"log/slog"
	"time"

	"github.com/hashicorp/golang-lru/v2/expirable"
	"github.com/tink-crypto/tink-go/v2/jwt"
)

// userJWTLifetime is how long a user JWT lasts
const userJWTLifetime = time.Hour

// verifiedUserJWTsKept is how many verified user JWTs are remembered
const verifiedUserJWTsKept = 10_000

// verifiedUserJWT is what a user JWT verified as, and when it expires
type verifiedUserJWT struct {
	subdomain, identityName, role string
	issuedAtMs                    int64
	expiresAt                     time.Time
}

// IssuedAtMsClaim is when a control, user or pre-auth JWT was issued, in milliseconds, as iat only has seconds and a JWT
// issued before its identity's credentials changed is refused
const IssuedAtMsClaim = "iat_ms"

// AUDIENCE STRINGS
var ControlAudience = "control"
var UserAudience = "user"
var PreAuthAudience = "preauth"

// //
// Creating the primitives
// //
func (config *SecurityConfig) createJWTPrimitives() error {

	mac, err := jwt.NewMAC(config.JWTKeySet)
	if err != nil {
		return fmt.Errorf("failed to create JWT MAC primitive: %w", err)
	}

	controlValidator, err := jwt.NewValidator(&jwt.ValidatorOpts{
		ExpectIssuedInThePast: true,
		ExpectedAudience:      &ControlAudience,
		IgnoreIssuer:          true, // Control tokens can be issued by any subdomain
	})

	if err != nil {
		return fmt.Errorf("failed to create JWT control validator: %w", err)
	}

	userValidator, err := jwt.NewValidator(&jwt.ValidatorOpts{
		ExpectIssuedInThePast: true,
		ExpectedAudience:      &UserAudience,
		IgnoreIssuer:          true, // We validate the subdomain externally
	})

	if err != nil {
		return fmt.Errorf("failed to create JWT user validator: %w", err)
	}

	preAuthValidator, err := jwt.NewValidator(&jwt.ValidatorOpts{
		ExpectIssuedInThePast: true,
		ExpectedAudience:      &PreAuthAudience,
		IgnoreIssuer:          true, // VerifyPreAuthJWTToken checks the subdomain
	})

	if err != nil {
		return fmt.Errorf("failed to create JWT pre-auth validator: %w", err)
	}

	config.jwtMac = mac
	config.verifiedUserJWTs = expirable.NewLRU[[sha256.Size]byte, verifiedUserJWT](verifiedUserJWTsKept, nil, userJWTLifetime)
	config.jwtControlValidator = controlValidator
	config.jwtUserValidator = userValidator
	config.jwtPreAuthValidator = preAuthValidator

	return nil
}

// signJWT is a JWT of subject from issuer for audience, with claims and when it was issued in milliseconds, and when
// it expires, after lifetime, or never with a lifetime of 0. A JWT issued in the millisecond its identity's credentials changed (credentialsChangedAt)
// is refused, as it can be from before the change, so it is issued in the next millisecond: a new device's token gets
// a JWT sooner than that, with no password to check first.
func (config *SecurityConfig) signJWT(subject, issuer, audience string, lifetime time.Duration, credentialsChangedAt int64, claims map[string]any) (string, time.Time, error) {
	now := time.Now()
	if wait := time.UnixMilli(credentialsChangedAt + 1).Sub(now); wait > 0 && wait <= time.Millisecond {
		time.Sleep(wait)
		now = time.Now()
	}
	expiresAt := now.Add(lifetime)
	var expires *time.Time
	if lifetime > 0 {
		expires = &expiresAt
	}
	claims[IssuedAtMsClaim] = now.UnixMilli()
	rawJWT, err := jwt.NewRawJWT(&jwt.RawJWTOptions{Subject: &subject, Issuer: &issuer, Audience: &audience,
		ExpiresAt: expires, WithoutExpiration: expires == nil, IssuedAt: &now, CustomClaims: claims})
	if err != nil {
		return "", time.Time{}, err
	}
	tokenString, err := config.jwtMac.ComputeMACAndEncode(rawJWT)
	if err != nil {
		return "", time.Time{}, err
	}
	return tokenString, expiresAt, nil
}

////
// CONTROL JWT
////

var ControlIssuer = "control"

// GenerateControlJWTToken is a JWT for the control admin, whose credentials last changed at credentialsChangedAt
func (config *SecurityConfig) GenerateControlJWTToken(userName string, role string, credentialsChangedAt int64) (string, time.Time, error) {
	return config.signJWT(userName, ControlIssuer, ControlAudience, time.Hour, credentialsChangedAt, map[string]any{"role": role})
}

// VerifyControlJWTToken is the control admin name and role a control JWT is for, and when it was issued in milliseconds
func (config *SecurityConfig) VerifyControlJWTToken(tokenStr string) (string, string, int64, error) {
	// Verify and parse in one step
	verifiedJWT, err := config.jwtMac.VerifyMACAndDecode(tokenStr, config.jwtControlValidator)
	if err != nil {
		return "", "", 0, err
	}

	subject, err := verifiedJWT.Subject()
	if err != nil {
		return "", "", 0, err
	}

	role, err := verifiedJWT.StringClaim("role")
	if err != nil {
		return "", "", 0, err
	}

	issuer, err := verifiedJWT.Issuer()
	if err != nil {
		return "", "", 0, err
	}

	if issuer != ControlIssuer {
		return "", "", 0, fmt.Errorf("invalid issuer: expected %s, got %s", ControlIssuer, issuer)
	}

	issuedAtMs, err := verifiedJWT.NumberClaim(IssuedAtMsClaim)
	if err != nil {
		return "", "", 0, err
	}
	return subject, string(role), int64(issuedAtMs), nil
}

////
// USER JWT
////

// GenerateUserJWTToken is a JWT for the site's identity, whose credentials last changed at credentialsChangedAt
func (config *SecurityConfig) GenerateUserJWTToken(subdomain string, identityName string, role string, credentialsChangedAt int64) (string, time.Time, error) {
	return config.signJWT(identityName, subdomain, UserAudience, userJWTLifetime, credentialsChangedAt, map[string]any{"role": role})
}

// VerifyUserJWTToken is the site, identity name and role a user JWT is for, and when it was issued in milliseconds. A
// client sends the same JWT with each request for an hour, and checking its MAC and reading its claims is most of what
// it costs, so what one verified as is remembered, by its hash, until it expires. Only that is remembered: its caller
// still reads the identity, so one disabled, deleted or given new credentials is refused at once. A JWT that does not
// verify is not remembered.
func (config *SecurityConfig) VerifyUserJWTToken(tokenStr string) (string, string, string, int64, error) {
	key := sha256.Sum256([]byte(tokenStr))
	if kept, ok := config.verifiedUserJWTs.Get(key); ok && time.Now().Before(kept.expiresAt) {
		return kept.subdomain, kept.identityName, kept.role, kept.issuedAtMs, nil
	}

	verifiedJWT, err := config.jwtMac.VerifyMACAndDecode(tokenStr, config.jwtUserValidator)
	if err != nil {
		slog.Info("Failed to VerifyMACAndDecode user JWT token ", "error", err)
		return "", "", "", 0, err
	}

	identityName, err := verifiedJWT.Subject()
	if err != nil {
		return "", "", "", 0, err
	}

	role, err := verifiedJWT.StringClaim("role")
	if err != nil {
		return "", "", "", 0, err
	}

	subdomain, err := verifiedJWT.Issuer()
	if err != nil {
		return "", "", "", 0, err
	}

	issuedAtMs, err := verifiedJWT.NumberClaim(IssuedAtMsClaim)
	if err != nil {
		return "", "", "", 0, err
	}

	// One that never expires is not made, and is verified each time
	if expiresAt, err := verifiedJWT.ExpiresAt(); err == nil {
		config.verifiedUserJWTs.Add(key, verifiedUserJWT{subdomain, identityName, role, int64(issuedAtMs), expiresAt})
	}
	return subdomain, identityName, role, int64(issuedAtMs), nil
}

///
// PREAUTH JWT (For TOTP flow)
///

func (config *SecurityConfig) GeneratePreAuthJWTToken(subdomain string, deviceName string) (string, time.Time, error) {
	// Issued by the site, which binds the password step to it
	// Its password was checked first, which takes longer than the millisecond its credentials changed in
	return config.signJWT(deviceName, subdomain, PreAuthAudience, 5*time.Minute, 0, map[string]any{})
}

// VerifyPreAuthJWTToken is the identity name a pre-auth JWT for the site is for, and when it was issued in milliseconds
func (config *SecurityConfig) VerifyPreAuthJWTToken(tokenStr string, subdomain string) (string, int64, error) {
	verifiedJWT, err := config.jwtMac.VerifyMACAndDecode(tokenStr, config.jwtPreAuthValidator)
	if err != nil {
		return "", 0, err
	}

	issuer, err := verifiedJWT.Issuer()
	if err != nil || issuer != subdomain {
		return "", 0, fmt.Errorf("pre-auth token is for a different site")
	}

	subject, err := verifiedJWT.Subject()
	if err != nil {
		return "", 0, err
	}

	issuedAtMs, err := verifiedJWT.NumberClaim(IssuedAtMsClaim)
	if err != nil {
		return "", 0, err
	}

	return subject, int64(issuedAtMs), nil
}
