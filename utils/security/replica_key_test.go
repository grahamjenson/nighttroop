package security_test

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/utils/security"
	"nighttroop.t1d.nz/utils/testutils"
)

// A replica's SSE-C key is the same each time for its DB, 32 bytes, different for each DB, and not a key of the key
// sets, as it is sent to S3
func TestReplicaKey(t *testing.T) {
	_, _, replica := testutils.GetTestServerConfig().Security.InUse()
	keysets := bytes.Buffer{}
	for _, rawKeySet := range strings.Split(security.DevKeySets, ",") {
		keySet, err := base64.RawStdEncoding.DecodeString(rawKeySet)
		require.NoError(t, err)
		keysets.Write(keySet)
	}
	keys := map[string]bool{}
	for _, name := range []string{"control", "site/aaaaaaaa", "site/aaaaaaab"} {
		key, err := replica.ReplicaKey(name)
		require.NoError(t, err)
		again, err := replica.ReplicaKey(name)
		require.NoError(t, err)
		require.Equal(t, key, again)
		raw, err := base64.StdEncoding.DecodeString(key)
		require.NoError(t, err)
		require.Len(t, raw, 32)
		require.False(t, bytes.Contains(keysets.Bytes(), raw), "not a key of the key sets")
		keys[key] = true
	}
	require.Len(t, keys, 3)
}
