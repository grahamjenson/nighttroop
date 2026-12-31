package security

import (
	"crypto/sha256"
	"slices"
	"sync"
	"time"

	"github.com/hashicorp/golang-lru/v2/expirable"
)

// signedOutFor is how long a JWT signed out is refused: as long as a user or control JWT lasts
const signedOutFor = time.Hour

// signedOutPerSite is how many JWTs signed out one site keeps refusing, more than its people sign out in an hour. Past
// it, the site's oldest is dropped, never another site's, so a site that signs out many JWTs of its own cannot bring
// back one that another site signed out.
const signedOutPerSite = 100

// signedOutJWT is the hash of a JWT signed out, refused until then
type signedOutJWT struct {
	hash  [sha256.Size]byte
	until time.Time
}

// signedOutJWTs are the JWTs signed out before they expire, by their site ("" for control's), in memory only, for the
// 100,000 sites that signed out one last. A restart forgets them, so one signed out works again until it expires.
type signedOutJWTs struct {
	mu     sync.Mutex
	bySite *expirable.LRU[string, []signedOutJWT]
}

func newSignedOutJWTs() *signedOutJWTs {
	return &signedOutJWTs{bySite: expirable.NewLRU[string, []signedOutJWT](100_000, nil, signedOutFor)}
}

// SignOut refuses the site's JWT (subdomain "" for a control JWT) from now until it would have expired, so a copy of
// a sign in's cookie stops working when its owner signs out, not up to an hour later
func (config *SecurityConfig) SignOut(subdomain, tokenStr string) {
	s, now := config.signedOut, time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	kept, _ := s.bySite.Peek(subdomain)
	kept = slices.DeleteFunc(slices.Clone(kept), func(jwt signedOutJWT) bool { return !now.Before(jwt.until) })
	kept = append(kept, signedOutJWT{hash: sha256.Sum256([]byte(tokenStr)), until: now.Add(signedOutFor)})
	s.bySite.Add(subdomain, kept[max(0, len(kept)-signedOutPerSite):])
}

// isSignedOut is whether the site's JWT, by its hash, was signed out
func (config *SecurityConfig) isSignedOut(subdomain string, hash [sha256.Size]byte) bool {
	s, now := config.signedOut, time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	kept, _ := s.bySite.Peek(subdomain)
	return slices.ContainsFunc(kept, func(jwt signedOutJWT) bool { return jwt.hash == hash && now.Before(jwt.until) })
}
