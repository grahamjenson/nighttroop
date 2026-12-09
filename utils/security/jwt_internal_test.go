package security

import (
	"crypto/sha256"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tink-crypto/tink-go/v2/jwt"

	"nighttroop.t1d.nz/utils/consts"
)

// A client sends the same user JWT with each request, so what it verified as is remembered: the next gives the same
// site, identity, role and time, without checking its MAC again. A JWT that is not the remembered one, by one
// character, is still refused.
func TestVerifiedUserJWTIsRemembered(t *testing.T) {
	cfg := NewSecurityConfig("", consts.Test, "localhost", false)
	token, _, err := cfg.GenerateUserJWTToken("somesite", "phone", "admin", 0)
	require.NoError(t, err)
	require.Zero(t, cfg.keys.Load().verifiedUserJWTs.Len(), "a JWT made is not remembered until it verifies")

	for range 2 {
		subdomain, name, role, issuedAtMs, err := cfg.VerifyUserJWTToken(token)
		require.NoError(t, err)
		require.Equal(t, []string{"somesite", "phone", "admin"}, []string{subdomain, name, role})
		require.InDelta(t, time.Now().UnixMilli(), issuedAtMs, 5000)
		require.Equal(t, 1, cfg.keys.Load().verifiedUserJWTs.Len())
	}

	// The first character of its MAC, all of whose bits count
	at := strings.LastIndex(token, ".") + 1
	other := token[:at] + string(map[bool]byte{true: 'B', false: 'A'}[token[at] == 'A']) + token[at+1:]
	_, _, _, _, err = cfg.VerifyUserJWTToken(other)
	require.Error(t, err)
	require.Equal(t, 1, cfg.keys.Load().verifiedUserJWTs.Len(), "a JWT that does not verify is not remembered")
}

// A remembered user JWT is refused once it expires, as one that is not remembered is
func TestRememberedUserJWTIsRefusedOnceExpired(t *testing.T) {
	cfg := NewSecurityConfig("", consts.Test, "localhost", false)
	subject, issuer, expired := "phone", "somesite", time.Now().Add(-time.Second)
	raw, err := jwt.NewRawJWT(&jwt.RawJWTOptions{Subject: &subject, Issuer: &issuer, Audience: &UserAudience, ExpiresAt: &expired,
		CustomClaims: map[string]any{"role": "admin", IssuedAtMsClaim: time.Now().Add(-time.Hour).UnixMilli()}})
	require.NoError(t, err)
	token, err := cfg.keys.Load().jwtMac.ComputeMACAndEncode(raw)
	require.NoError(t, err)
	// As it was remembered while it was valid
	cfg.keys.Load().verifiedUserJWTs.Add(sha256.Sum256([]byte(token)), verifiedUserJWT{"somesite", "phone", "admin", 1, expired})

	_, _, _, _, err = cfg.VerifyUserJWTToken(token)
	require.ErrorContains(t, err, "expired")
}

// A user JWT is verified on each request that has one: about 16 µs and 113 allocations when its MAC is checked, and
// under 1 µs when it is remembered
func BenchmarkVerifyUserJWTToken(b *testing.B) {
	cfg := NewSecurityConfig("", consts.Test, "localhost", false)
	token, _, err := cfg.GenerateUserJWTToken("somesite", "phone", "admin", 0)
	require.NoError(b, err)
	b.ReportAllocs()
	for b.Loop() {
		if _, _, _, _, err := cfg.VerifyUserJWTToken(token); err != nil {
			b.Fatal(err)
		}
	}
}
