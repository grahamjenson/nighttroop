package push

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A site's admin can add a push credential, send a test push with it and delete it, without end, and each has a new
// ID. The tokens of only the maxCachedCredentials last used are kept, so they do not fill the server's memory.
func TestTokenCachesKeepTheLastUsedCredentials(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	apns, fcm, now := &APNs{}, &FCM{}, time.Now()
	account := `{"type": "service_account", "client_email": "push@t1d-carer.iam.gserviceaccount.com", "private_key": "a key"}`
	use := func(id int64) string {
		jwt, err := apns.providerToken(Signer{ID: id, TeamID: "TEAM123456", KeyID: "ABC123DEFG", Key: key}, now)
		require.NoError(t, err)
		_, err = fcm.tokenSource(id, account)
		require.NoError(t, err)
		return jwt
	}
	first := use(0)
	for id := int64(1); id < maxCachedCredentials+100; id++ {
		use(id)
		// A credential that still sends pushes keeps its token, as Apple refuses a key's tokens made too often
		if id%1000 == 0 {
			require.Equal(t, first, use(0), "a credential in use")
		}
	}
	require.Equal(t, maxCachedCredentials, apns.tokens.Len(), "the APNs provider tokens kept")
	require.Equal(t, maxCachedCredentials, fcm.sources.Len(), "the FCM token sources kept")
	require.Equal(t, first, use(0), "a credential in use")
	require.True(t, fcm.sources.Contains(0), "a credential in use")
	// One not used since is forgotten, and its token is made again when it next sends a push
	require.False(t, apns.tokens.Contains(1))
	require.False(t, fcm.sources.Contains(1))
	require.NotEmpty(t, use(1))
}

// A deleted credential's tokens are forgotten at once, those of the others are kept, and one with none is no error
func TestForgetDropsADeletedCredentialsTokens(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	apns, fcm := DefaultAPNs, DefaultFCM
	DefaultAPNs, DefaultFCM = &APNs{}, &FCM{}
	t.Cleanup(func() { DefaultAPNs, DefaultFCM = apns, fcm })
	Forget(1)
	for id := range int64(2) {
		_, err := DefaultAPNs.providerToken(Signer{ID: id, TeamID: "TEAM123456", KeyID: "ABC123DEFG", Key: key}, time.Now())
		require.NoError(t, err)
		_, err = DefaultFCM.tokenSource(id, `{"type": "service_account", "client_email": "push@t1d-carer.iam.gserviceaccount.com", "private_key": "a key"}`)
		require.NoError(t, err)
	}

	Forget(1)
	require.False(t, DefaultAPNs.tokens.Contains(1), "the deleted credential's APNs provider token")
	require.False(t, DefaultFCM.sources.Contains(1), "the deleted credential's FCM token source")
	require.True(t, DefaultAPNs.tokens.Contains(0), "another credential's APNs provider token")
	require.True(t, DefaultFCM.sources.Contains(0), "another credential's FCM token source")
}
