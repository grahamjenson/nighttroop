package security

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

// A Nightscout token is checked with bcrypt once an hour, as long as a JWT from it lasts: each result is kept for the
// hour, and checked again after it, or at once for a new hash
func TestATokenIsCheckedWithBcryptOnceAnHour(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("token"), bcrypt.MinCost)
	require.NoError(t, err)
	newHash, err := bcrypt.GenerateFromPassword([]byte("token"), bcrypt.MinCost)
	require.NoError(t, err)

	tests := []struct {
		name     string
		password string
		hash     string
		ago      time.Duration
		matches  bool
		checked  int64
	}{
		{"a token sent again in the hour is not checked", "token", string(hash), 59 * time.Minute, true, 0},
		{"a wrong token sent again in the hour is not checked", "wrong", string(hash), 59 * time.Minute, false, 0},
		{"a token sent after the hour is checked", "token", string(hash), time.Hour, true, 1},
		{"a token of a new hash is checked", "token", string(newHash), time.Minute, true, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewPasswordVerifier()
			require.Equal(t, tt.password == "token", p.VerifyPasswordWithCache(tt.password, string(hash)))
			entry, _ := p.cache.Get(passwordCacheKey(tt.password, string(hash)))
			entry.verifiedAt = time.Now().Add(-tt.ago)
			p.cache.Add(passwordCacheKey(tt.password, string(hash)), entry)

			require.Equal(t, tt.matches, p.VerifyPasswordWithCache(tt.password, tt.hash))
			require.Equal(t, 1+tt.checked, p.verified.Load())
		})
	}
}
