package push

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// verifyJWT checks an ES256 JWT is signed by the key, and is its header and claims
func verifyJWT(t *testing.T, jwt string, key *ecdsa.PublicKey) (map[string]any, map[string]any) {
	parts := strings.Split(jwt, ".")
	require.Len(t, parts, 3)
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	require.NoError(t, err)
	require.Len(t, signature, 64)
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	require.True(t, ecdsa.Verify(key, digest[:], new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:])))
	decode := func(part string) map[string]any {
		b, err := base64.RawURLEncoding.DecodeString(part)
		require.NoError(t, err)
		m := map[string]any{}
		require.NoError(t, json.Unmarshal(b, &m))
		return m
	}
	return decode(parts[0]), decode(parts[1])
}

// fakeAPNs is Apple's push service over HTTP/2, answering each push with status and reason, and keeping what it got
func fakeAPNs(t *testing.T, status int, reason string) (*APNs, *[]*http.Request) {
	got := []*http.Request{}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, 2, r.ProtoMajor, "Apple's push service needs HTTP/2")
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		got = append(got, r.Clone(r.Context()))
		w.WriteHeader(status)
		if reason != "" {
			_ = json.NewEncoder(w).Encode(map[string]string{"reason": reason})
		}
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	return &APNs{Client: server.Client(), Host: server.URL}, &got
}

func TestAPNsSend(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	signer := Signer{ID: 1, TeamID: "TEAM123456", KeyID: "ABC123DEFG", Key: key}

	apns, got := fakeAPNs(t, http.StatusOK, "")
	require.NoError(t, apns.Send(t.Context(), signer, "a1b2", "com.TEAM123456.loopkit.Loop", true, []byte(`{"aps":{}}`), "", 0))
	require.Len(t, *got, 1)
	r := (*got)[0]
	require.Equal(t, "/3/device/a1b2", r.URL.Path)
	require.Equal(t, "com.TEAM123456.loopkit.Loop", r.Header.Get("apns-topic"))
	require.Equal(t, "alert", r.Header.Get("apns-push-type"))
	require.Empty(t, r.Header.Values("apns-collapse-id"))
	require.Empty(t, r.Header.Values("apns-expiration"), "a push with no expiry says none")
	require.Empty(t, r.Header.Values("apns-priority"))
	jwt, found := strings.CutPrefix(r.Header.Get("authorization"), "bearer ")
	require.True(t, found)
	header, claims := verifyJWT(t, jwt, &key.PublicKey)
	require.Equal(t, map[string]any{"alg": "ES256", "kid": "ABC123DEFG"}, header)
	require.Equal(t, "TEAM123456", claims["iss"])
	body, _ := io.ReadAll(r.Body)
	require.JSONEq(t, `{"aps":{}}`, string(body))

	// The provider token is used again until it is providerTokenAge old
	require.NoError(t, apns.Send(t.Context(), signer, "a1b2", "com.TEAM123456.loopkit.Loop", true, []byte(`{}`), "abc123", 7*time.Minute))
	require.Equal(t, r.Header.Get("authorization"), (*got)[1].Header.Get("authorization"))
	require.Equal(t, "abc123", (*got)[1].Header.Get("apns-collapse-id"), "the push takes the place of the one shown with the same ID")
	// A push that expires says when, as a UNIX time in seconds, and that it is to be delivered at once
	expires, err := strconv.ParseInt((*got)[1].Header.Get("apns-expiration"), 10, 64)
	require.NoError(t, err)
	require.InDelta(t, time.Now().Add(7*time.Minute).Unix(), expires, 5)
	require.Equal(t, "10", (*got)[1].Header.Get("apns-priority"))
	again, err := apns.providerToken(signer, time.Now().Add(providerTokenAge))
	require.NoError(t, err)
	require.NotEqual(t, jwt, again)
}

// What Apple answers is a gone token, or an error with its reason
func TestAPNsRefusals(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	signer := Signer{ID: 2, TeamID: "TEAM123456", KeyID: "ABC123DEFG", Key: key}
	tests := []struct {
		name   string
		status int
		reason string
		gone   bool
		err    string
		// retry is a refusal that can pass if the push is sent again, and newToken one that needs a new provider token
		retry, newToken bool
	}{
		{"an app uninstalled", http.StatusGone, "Unregistered", true, "", false, false},
		{"a token that expired", http.StatusGone, "ExpiredToken", true, "", false, false},
		{"a token of the other environment", http.StatusBadRequest, "BadDeviceToken", false, "(400 BadDeviceToken): it is not a token of this registration's environment", false, false},
		{"a token of another app", http.StatusBadRequest, "DeviceTokenNotForTopic", false, "(400 DeviceTokenNotForTopic): it is a token of another app", false, false},
		{"a topic the key cannot push to", http.StatusBadRequest, "TopicDisallowed", false, "400 TopicDisallowed", false, false},
		{"a payload Apple cannot read", http.StatusBadRequest, "PayloadEmpty", false, "400 PayloadEmpty", false, false},
		{"a provider token Apple refuses", http.StatusForbidden, "InvalidProviderToken", false, "403 InvalidProviderToken", false, false},
		{"a provider token that is too old", http.StatusForbidden, "ExpiredProviderToken", false, "403 ExpiredProviderToken", true, true},
		{"too many pushes", http.StatusTooManyRequests, "TooManyRequests", false, "429 TooManyRequests", true, false},
		{"Apple failed", http.StatusInternalServerError, "InternalServerError", false, "500 InternalServerError", true, false},
		{"Apple is busy", http.StatusServiceUnavailable, "ServiceUnavailable", false, "503 ServiceUnavailable", true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			apns, _ := fakeAPNs(t, tt.status, tt.reason)
			err := apns.Send(t.Context(), signer, "a1b2", "com.TEAM123456.loopkit.Loop", false, []byte(`{}`), "", 0)
			if tt.gone {
				require.ErrorIs(t, err, ErrTokenGone)
				return
			}
			require.ErrorContains(t, err, tt.err)
			require.NotErrorIs(t, err, ErrTokenGone)
			require.Equal(t, tt.reason == "BadDeviceToken" || tt.reason == "DeviceTokenNotForTopic", errors.Is(err, ErrTokenMismatch))
			retry, ok := errors.AsType[*RetryError](err)
			require.Equal(t, tt.retry, ok)
			require.Equal(t, tt.newToken, ok && retry.NewToken)
			if tt.status == http.StatusForbidden {
				require.False(t, apns.tokens.Contains(signer.ID), "a refused provider token is made again")
			}
		})
	}
}

// A push that cannot reach Apple says why, without the device token that is in its URL
func TestAPNsUnreachableHidesToken(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	apns := &APNs{Client: server.Client(), Host: server.URL}
	token := strings.Repeat("ab", 32)
	err = apns.Send(t.Context(), Signer{ID: 1, TeamID: "TEAM123456", KeyID: "ABC123DEFG", Key: key}, token,
		"com.TEAM123456.loopkit.Loop", true, []byte(`{}`), "", 0)
	require.ErrorContains(t, err, "cannot reach Apple's push service")
	require.ErrorContains(t, err, "connection refused")
	_, retry := errors.AsType[*RetryError](err)
	require.True(t, retry, "a push that did not reach Apple can pass if it is sent again")
	require.NotContains(t, err.Error(), token)
}
