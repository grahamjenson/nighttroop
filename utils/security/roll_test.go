package security_test

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/security"
)

// keys is a server's security with the key sets
func keys(t *testing.T, keySets string) *security.SecurityConfig {
	t.Helper()
	require.NoError(t, security.CheckKeySets(keySets, consts.Production))
	return security.NewSecurityConfig(keySets, consts.Production, "localhost", false)
}

// made is what a server with the key sets makes: a ciphertext, a user's JWT, a backup, a host MAC and a replica key
type made struct{ ciphertext, jwt, backup, mac, replicaKey string }

func makeWith(t *testing.T, sec *security.SecurityConfig) made {
	t.Helper()
	ciphertext, err := sec.EncryptFor(security.PurposeConnector, "sitea", "dexcom password")
	require.NoError(t, err)
	jwt, _, err := sec.GenerateUserJWTToken("sitea", "admin", "admin", 0)
	require.NoError(t, err)
	var backup bytes.Buffer
	writer, err := sec.EncryptingWriterFor(&backup, "host/sites/sitea.tar.enc")
	require.NoError(t, err)
	_, err = writer.Write([]byte("a backup"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	mac, err := sec.MACFor(security.PurposeNightscoutHost, "ns.example.com")
	require.NoError(t, err)
	replicaKey, err := sec.ReplicaKey("control")
	require.NoError(t, err)
	return made{ciphertext, jwt, backup.String(), mac, replicaKey}
}

// reads is whether a server with the key sets decrypts the ciphertext, verifies the JWT and decrypts the backup
func reads(t *testing.T, sec *security.SecurityConfig, m made) (ciphertext, jwt, backup bool) {
	t.Helper()
	plaintext, err := sec.DecryptFor(security.PurposeConnector, "sitea", m.ciphertext)
	ciphertext = err == nil && plaintext == "dexcom password"
	_, _, _, _, err = sec.VerifyUserJWTToken(m.jwt)
	jwt = err == nil
	if reader, err := sec.DecryptingReaderFor(strings.NewReader(m.backup), "host/sites/sitea.tar.enc"); err == nil {
		content, err := io.ReadAll(reader)
		backup = err == nil && string(content) == "a backup"
	}
	return ciphertext, jwt, backup
}

// A rolled KEY_SETS encrypts and signs with its new keys, and still reads all the old keys made. Without its old
// encryption and JWT keys it no longer reads the old ciphertext or JWT, and still reads the old backup. The MAC key
// set does not roll, so host MACs and the control DB's replica key stay the same.
func TestRollKeySets(t *testing.T) {
	oldKeySets, err := security.DropOldKeySets(mustRoll(t, security.DevKeySets))
	require.NoError(t, err)
	bothKeySets := mustRoll(t, oldKeySets)
	newKeySets, err := security.DropOldKeySets(bothKeySets)
	require.NoError(t, err)
	require.Len(t, strings.Split(bothKeySets, ","), 4)
	oldKeys, bothKeys, newKeys := keys(t, oldKeySets), keys(t, bothKeySets), keys(t, newKeySets)
	fromOld, fromBoth, fromNew := makeWith(t, oldKeys), makeWith(t, bothKeys), makeWith(t, newKeys)

	tests := []struct {
		name                    string
		sec                     *security.SecurityConfig
		made                    made
		ciphertext, jwt, backup bool
	}{
		{"both read the old", bothKeys, fromOld, true, true, true},
		{"both read their own", bothKeys, fromBoth, true, true, true},
		{"both make with the new key, which the old cannot read", oldKeys, fromBoth, false, false, false},
		{"the new reads what both made", newKeys, fromBoth, true, true, true},
		{"the new reads only the old backup", newKeys, fromOld, false, false, true},
		{"the old cannot read the new", oldKeys, fromNew, false, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ciphertext, jwt, backup := reads(t, tt.sec, tt.made)
			require.Equal(t, []bool{tt.ciphertext, tt.jwt, tt.backup}, []bool{ciphertext, jwt, backup}, "ciphertext, JWT, backup")
		})
	}

	for _, m := range []made{fromBoth, fromNew} {
		require.Equal(t, fromOld.mac, m.mac, "the host MAC")
		require.Equal(t, fromOld.replicaKey, m.replicaKey, "the replica key")
	}
	require.False(t, strings.HasPrefix(fromOld.ciphertext, bothKeys.PrimaryKeyPrefix()))
	require.True(t, strings.HasPrefix(fromOld.ciphertext, oldKeys.PrimaryKeyPrefix()))
	require.True(t, strings.HasPrefix(fromBoth.ciphertext, bothKeys.PrimaryKeyPrefix()))
	require.Equal(t, bothKeys.PrimaryKeyPrefix(), newKeys.PrimaryKeyPrefix())
	require.Len(t, fromBoth.ciphertext, len(fromOld.ciphertext), "a ciphertext is as long with any key, so it fits its column")

	// Rolled again, and again: every key before still reads
	again := keys(t, mustRoll(t, mustRoll(t, bothKeySets)))
	for _, m := range []made{fromOld, fromBoth} {
		ciphertext, jwt, backup := reads(t, again, m)
		require.Equal(t, []bool{true, true, true}, []bool{ciphertext, jwt, backup})
	}
}

func mustRoll(t *testing.T, keySets string) string {
	t.Helper()
	rolled, err := security.RollKeySets(keySets)
	require.NoError(t, err)
	return rolled
}

// KEY_SETS that cannot be read is not rolled, and its old keys are not removed
func TestRollKeySetsRefusesBadKeySets(t *testing.T) {
	cut := security.DevKeySets[:len(security.DevKeySets)-20]
	for _, keySets := range []string{"", "a,b,c,d", cut, strings.Join(strings.Split(security.DevKeySets, ",")[:3], ",")} {
		_, err := security.RollKeySets(keySets)
		require.Error(t, err)
		_, err = security.DropOldKeySets(keySets)
		require.Error(t, err)
	}
}
