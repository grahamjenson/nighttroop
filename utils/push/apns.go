package push

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	lru "github.com/hashicorp/golang-lru/v2"
	"nighttroop.t1d.nz/utils/httputils"
)

// providerTokenAge is how long a provider token is used for: Apple refuses one older than an hour, and one made again
// within 20 minutes
const providerTokenAge = 40 * time.Minute

// ErrTokenGone is a push to a device token the push service says is no longer the app's, so is deleted
var ErrTokenGone = errors.New("the push token is no longer registered")

// ErrTokenMismatch is a push Apple refuses as the registration is not what its device token was made for. The
// registration is kept with what to mend, as the app that registers again with what is right gets its pushes.
var ErrTokenMismatch = errors.New("Apple refused the device token")

// mismatches is what is wrong, in plain words, for each of Apple's reasons that is an ErrTokenMismatch
var mismatches = map[string]string{
	"BadDeviceToken":         "it is not a token of this registration's environment. The app's build type (debug, or TestFlight and App Store) or its production flag is probably wrong",
	"DeviceTokenNotForTopic": "it is a token of another app. The registration's bundle ID is probably wrong",
}

// Signer is what signs an APNs credential's provider tokens: its team ID, key ID and .p8 key. ID tells credentials
// apart, so each one's token is made again only as it ages.
type Signer struct {
	ID     int64
	TeamID string
	KeyID  string
	Key    *ecdsa.PrivateKey
}

// APNs sends pushes through Apple's push service, over HTTP/2, which Go's client uses with Apple's servers
type APNs struct {
	Client *http.Client
	// Host is where pushes go, Apple's production or sandbox server when empty, as the device token's build needs
	Host string

	mu     sync.Mutex
	tokens *lru.Cache[int64, providerToken]
}

type providerToken struct {
	jwt string
	at  time.Time
}

// maxCachedCredentials is the most push credentials whose tokens are kept in memory, far more than a server's sites
// send pushes with. A site can add a credential, send a test push with it and delete it without end, each with a new
// ID, so past it the token of the one used longest ago is forgotten, and is made again if it sends another push.
const maxCachedCredentials = 4096

// newTokenCache keeps a V for each of the maxCachedCredentials push credentials last used, by its ID
func newTokenCache[V any]() *lru.Cache[int64, V] {
	cache, _ := lru.New[int64, V](maxCachedCredentials)
	return cache
}

// Forget drops the tokens kept for the push credential with the ID, as it is deleted, so it does not take the place
// of a credential that still sends pushes
func Forget(credentialID int64) {
	DefaultAPNs.forget(credentialID)
	DefaultFCM.forget(credentialID)
}

// forget drops the provider token kept for the credential, if there is one
func (a *APNs) forget(credentialID int64) {
	a.forgetToken(credentialID, "")
}

// forgetToken drops the provider token kept for the credential if it is jwt, or any with no jwt. A token Apple
// refused is dropped once, so pushes sent at the same time with it do not each drop the token made after it.
func (a *APNs) forgetToken(credentialID int64, jwt string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.tokens == nil {
		return
	}
	if token, ok := a.tokens.Peek(credentialID); ok && (jwt == "" || token.jwt == jwt) {
		a.tokens.Remove(credentialID)
	}
}

// DefaultAPNs sends the server's APNs pushes
var DefaultAPNs = &APNs{Client: &http.Client{Timeout: 10 * time.Second}}

// Send pushes the JSON payload to the app with the bundle ID (its topic) on the device with the token. A device token
// that is no longer the app's (410) is ErrTokenGone, one of another environment or app is an ErrTokenMismatch, which
// a sandbox token sent to production is, and any other refusal says Apple's reason. A failure that can pass if the
// push is sent again is a RetryError: Apple does not answer, is busy (429) or failed (5xx), or says the provider token
// is too old (403 ExpiredProviderToken). With a collapseID, the device shows the push in place of the one it shows
// with the same ID. With an expiresIn, Apple stops trying to deliver the push that long from now, and is told to
// deliver it at once (priority 10, which is also what Apple says it does for an alert with no priority).
func (a *APNs) Send(ctx context.Context, signer Signer, deviceToken string, topic string, production bool, payload []byte, collapseID string, expiresIn time.Duration) error {
	jwt, err := a.providerToken(signer, time.Now())
	if err != nil {
		return err
	}
	host := a.Host
	if host == "" {
		host = "https://api.sandbox.push.apple.com"
		if production {
			host = "https://api.push.apple.com"
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, host+"/3/device/"+deviceToken, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("authorization", "bearer "+jwt)
	req.Header.Set("apns-topic", topic)
	req.Header.Set("apns-push-type", "alert")
	if collapseID != "" {
		req.Header.Set("apns-collapse-id", collapseID)
	}
	if expiresIn > 0 {
		req.Header.Set("apns-expiration", strconv.FormatInt(time.Now().Add(expiresIn).Unix(), 10))
		req.Header.Set("apns-priority", "10")
	}
	resp, err := a.Client.Do(req)
	if err != nil {
		// Its URL has the device token, which is never shown
		return &RetryError{Err: fmt.Errorf("cannot reach Apple's push service: %w", httputils.WithoutURL(err))}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	var refused struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&refused)
	if resp.StatusCode == http.StatusGone || refused.Reason == "Unregistered" {
		return ErrTokenGone
	}
	if wrong, ok := mismatches[refused.Reason]; ok {
		return fmt.Errorf("%w (%d %s): %s", ErrTokenMismatch, resp.StatusCode, refused.Reason, wrong)
	}
	err = fmt.Errorf("Apple refused the push: %d %s", resp.StatusCode, refused.Reason)
	if resp.StatusCode == http.StatusForbidden {
		// A provider token Apple refuses is made again next time, as the key may have been replaced
		a.forgetToken(signer.ID, jwt)
		if refused.Reason == "ExpiredProviderToken" {
			return &RetryError{Err: err, NewToken: true}
		}
	}
	return refusal(resp, err)
}

// providerToken is the signer's JWT that authorizes pushes, made again once it is providerTokenAge old
func (a *APNs) providerToken(signer Signer, now time.Time) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.tokens == nil {
		a.tokens = newTokenCache[providerToken]()
	}
	if token, ok := a.tokens.Get(signer.ID); ok && now.Sub(token.at) < providerTokenAge {
		return token.jwt, nil
	}
	header, _ := json.Marshal(map[string]string{"alg": "ES256", "kid": signer.KeyID})
	claims, _ := json.Marshal(map[string]any{"iss": signer.TeamID, "iat": now.Unix()})
	unsigned := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(unsigned))
	r, s, err := ecdsa.Sign(rand.Reader, signer.Key, digest[:])
	if err != nil {
		return "", fmt.Errorf("cannot sign an APNs provider token: %w", err)
	}
	// ES256 is R then S, each 32 bytes
	signature := make([]byte, 64)
	r.FillBytes(signature[:32])
	s.FillBytes(signature[32:])
	jwt := unsigned + "." + base64.RawURLEncoding.EncodeToString(signature)
	a.tokens.Add(signer.ID, providerToken{jwt: jwt, at: now})
	return jwt, nil
}
