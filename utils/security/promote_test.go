package security_test

import (
	"bytes"
	"fmt"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/utils/security"
	"nighttroop.t1d.nz/utils/testutils"
)

// used is what one request makes with the keys, and reads back at once: it is an error if any of it fails
func used(sec *security.SecurityConfig) (made, error) {
	var m made
	var err error
	if m.ciphertext, err = sec.EncryptFor(security.PurposeConnector, "sitea", "dexcom password"); err != nil {
		return m, err
	}
	if m.jwt, err = sec.GenerateReportJWTToken("sitea", "clinician", 1); err != nil {
		return m, err
	}
	var backup bytes.Buffer
	writer, err := sec.EncryptingWriterFor(&backup, "host/sites/sitea.tar.enc")
	if err == nil {
		_, err = writer.Write([]byte("a backup"))
	}
	if err == nil {
		err = writer.Close()
	}
	if err != nil {
		return m, err
	}
	m.backup = backup.String()
	if m.mac, err = sec.MACFor(security.PurposeNightscoutHost, "ns.example.com"); err != nil {
		return m, err
	}
	_, _, replica := sec.InUse()
	if m.replicaKey, err = replica.ReplicaKey("control"); err != nil {
		return m, err
	}
	// A sign in, checked twice: the second is answered from what the first verified as
	signIn, _, err := sec.GenerateUserJWTToken("sitea", "phone", "admin", 0)
	for range 2 {
		if err == nil {
			_, _, _, _, err = sec.VerifyUserJWTToken(signIn)
		}
	}
	if err != nil {
		return m, err
	}
	if ciphertext, jwt, backup := reads(sec, m); !ciphertext || !jwt || !backup {
		return m, fmt.Errorf("made and not read back: ciphertext %t, JWT %t, backup %t", ciphertext, jwt, backup)
	}
	return m, nil
}

// A promote, and a promote back, while requests encrypt, decrypt, sign and verify: each request sees the keys of
// before or of after, never some of each, so all of them succeed, and all they made is read afterwards with either
// generation the primary. Run with -race, it also shows that no request reads the keys while they change.
func TestPromoteWhileTheKeysAreInUse(t *testing.T) {
	generations := testutils.KeyGenerations(t, "2027A")
	sec := keys(t, security.KeySets{}, generations...)
	before := makeWith(t, sec)
	prefixes := []string{generations[0].EncryptionKeyPrefixes()[0], generations[1].EncryptionKeyPrefixes()[0]}

	const requesters, promotes = 8, 40
	var done atomic.Int64
	var failed atomic.Bool
	stop := make(chan struct{})
	all, errs := make([][]made, requesters), make([]error, requesters)
	var wg sync.WaitGroup
	for i := range requesters {
		wg.Go(func() {
			for errs[i] == nil {
				select {
				case <-stop:
					return
				default:
				}
				var m made
				m, errs[i] = used(sec)
				all[i] = append(all[i], m)
				if errs[i] != nil {
					failed.Store(true)
				}
				done.Add(1)
			}
		})
	}
	// Each promote waits for requests to finish with the primary it made, so both primaries are used
	for i := range promotes {
		record := security.KeySets{}
		if i%2 == 0 {
			record.Primary = "2027A"
		}
		require.NoError(t, sec.UseKeySets(generations, record))
		require.Equal(t, prefixes[(i+1)%2], sec.PrimaryKeyPrefix())
		for was := done.Load(); done.Load() < was+2*requesters && !failed.Load(); {
			runtime.Gosched()
		}
	}
	close(stop)
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}

	byPrefix := map[string]int{}
	for _, record := range []security.KeySets{{}, {Primary: "2027A"}} {
		require.NoError(t, sec.UseKeySets(generations, record))
		for _, m := range append(slices.Concat(all...), before) {
			ciphertext, jwt, backup := reads(sec, m)
			require.Equal(t, []bool{true, true, true}, []bool{ciphertext, jwt, backup}, "ciphertext, JWT, backup, with the primary %q", record.Primary)
			require.Equal(t, before.mac, m.mac, "the host MAC never moves")
			require.Equal(t, before.replicaKey, m.replicaKey, "a promote does not move the replica key")
			byPrefix[m.ciphertext[:6]]++
		}
	}
	require.Len(t, byPrefix, 2, "each ciphertext is encrypted with one of the two generations")
	require.Positive(t, byPrefix[prefixes[0]])
	require.Positive(t, byPrefix[prefixes[1]])
}
