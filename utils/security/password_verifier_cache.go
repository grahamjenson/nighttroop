package security

import (
	"crypto/sha256"
	"encoding/hex"
	"sync/atomic"
	"time"

	lru "github.com/hashicorp/golang-lru/v2"
	"golang.org/x/crypto/bcrypt"
)

type passwordCacheEntry struct {
	verifiedAt time.Time
	// matches is whether the password is the hash's
	matches bool
}

// PasswordVerifier checks a password against its bcrypt hash. A Nightscout token is sent with every request and bcrypt
// is slow on purpose, so VerifyPasswordWithCache keeps each result for an hour, as long as a JWT from the token lasts.
// Only Nightscout tokens use the cache. Its key has the hash, so a token reset is checked again at once.
type PasswordVerifier struct {
	cache *lru.Cache[string, passwordCacheEntry]
	ttl   time.Duration
	// verified counts the passwords VerifyPassword checked
	verified atomic.Int64
}

func NewPasswordVerifier() *PasswordVerifier {
	cache, err := lru.New[string, passwordCacheEntry](10_000)
	if err != nil {
		panic(err)
	}

	return &PasswordVerifier{
		cache: cache,
		ttl:   time.Hour,
	}
}

func (p *PasswordVerifier) VerifyPassword(plainPassword, storedHash string) bool {
	p.verified.Add(1)
	err := bcrypt.CompareHashAndPassword([]byte(storedHash), []byte(plainPassword))
	return err == nil
}

// VerifyPasswordWithCache is VerifyPassword, checked once for the cache's time. A wrong password is kept as a right one
// is, as it stays wrong for its hash, so a token that no longer works costs one check, however often it is sent.
func (p *PasswordVerifier) VerifyPasswordWithCache(plainPassword, storedHash string) bool {
	key := passwordCacheKey(plainPassword, storedHash)

	if entry, ok := p.cache.Get(key); ok {
		if time.Since(entry.verifiedAt) < p.ttl {
			return entry.matches
		}

		p.cache.Remove(key)
	}

	// Counted with VerifyPassword's, as a password checked here costs as much
	p.verified.Add(1)
	matches := bcrypt.CompareHashAndPassword([]byte(storedHash), []byte(plainPassword)) == nil
	p.cache.Add(key, passwordCacheEntry{verifiedAt: time.Now(), matches: matches})
	return matches
}

func passwordCacheKey(password, hash string) string {
	h := sha256.New()
	h.Write([]byte(hash))
	h.Write([]byte{0})
	h.Write([]byte(password))

	return hex.EncodeToString(h.Sum(nil))
}
