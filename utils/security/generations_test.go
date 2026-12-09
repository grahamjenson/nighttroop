package security_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tink-crypto/tink-go/v2/aead"
	"github.com/tink-crypto/tink-go/v2/insecurecleartextkeyset"
	"github.com/tink-crypto/tink-go/v2/keyset"
	tinkpb "github.com/tink-crypto/tink-go/v2/proto/tink_go_proto"
	"google.golang.org/protobuf/proto"

	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/security"
	"nighttroop.t1d.nz/utils/testutils"
)

// keys is a server's security with the generations of keys, and the control DB's record of them
func keys(t *testing.T, record security.KeySets, generations ...*security.Generation) *security.SecurityConfig {
	t.Helper()
	sec := security.NewSecurityConfig("", consts.Test, "localhost", false)
	require.NoError(t, sec.UseKeySets(generations, record))
	return sec
}

// made is what a server makes with its keys: a ciphertext, a report link's JWT, a backup, a host MAC and a replica key
type made struct{ ciphertext, jwt, backup, mac, replicaKey string }

func makeWith(t *testing.T, sec *security.SecurityConfig) made {
	t.Helper()
	ciphertext, err := sec.EncryptFor(security.PurposeConnector, "sitea", "dexcom password")
	require.NoError(t, err)
	jwt, err := sec.GenerateReportJWTToken("sitea", "clinician", 1)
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

// reads is whether a server with the keys decrypts the ciphertext, verifies the JWT and decrypts the backup
func reads(sec *security.SecurityConfig, m made) (ciphertext, jwt, backup bool) {
	plaintext, err := sec.DecryptFor(security.PurposeConnector, "sitea", m.ciphertext)
	ciphertext = err == nil && plaintext == "dexcom password"
	name, _, err := sec.VerifyReportJWTToken(m.jwt, "sitea")
	jwt = err == nil && name == "clinician"
	if reader, err := sec.DecryptingReaderFor(strings.NewReader(m.backup), "host/sites/sitea.tar.enc"); err == nil {
		content, err := io.ReadAll(reader)
		backup = err == nil && string(content) == "a backup"
	}
	return ciphertext, jwt, backup
}

// A KEY_SET_<NAME> added to a server changes nothing but what it can read: KEY_SETS still encrypts and signs. Once
// the control DB records the new generation as the primary, it encrypts and signs, and each generation still reads
// what the other made. Host MACs and the replica key are the same all the while.
func TestTwoGenerations(t *testing.T) {
	generations := testutils.KeyGenerations(t, "2027A")
	first, added := keys(t, security.KeySets{}, generations[0]), keys(t, security.KeySets{}, generations...)
	promoted := keys(t, security.KeySets{Primary: "2027A"}, generations...)
	fromFirst, fromAdded, fromPromoted := makeWith(t, first), makeWith(t, added), makeWith(t, promoted)

	tests := []struct {
		name                    string
		sec                     *security.SecurityConfig
		made                    made
		ciphertext, jwt, backup bool
	}{
		{"with a generation added, the server reads what KEY_SETS made", added, fromFirst, true, true, true},
		{"with a generation added, the server still makes with KEY_SETS", first, fromAdded, true, true, true},
		{"promoted, the server reads what KEY_SETS made", promoted, fromFirst, true, true, true},
		{"promoted, the server makes with the new generation, which KEY_SETS cannot read", first, fromPromoted, false, false, false},
		{"not promoted, the server reads what the new generation made", added, fromPromoted, true, true, true},
		{"promoted, the server reads its own", promoted, fromPromoted, true, true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ciphertext, jwt, backup := reads(tt.sec, tt.made)
			require.Equal(t, []bool{tt.ciphertext, tt.jwt, tt.backup}, []bool{ciphertext, jwt, backup}, "ciphertext, JWT, backup")
		})
	}

	for _, m := range []made{fromAdded, fromPromoted} {
		require.Equal(t, fromFirst.mac, m.mac, "the host MAC")
		require.Equal(t, fromFirst.replicaKey, m.replicaKey, "the replica key")
	}
	require.Equal(t, first.PrimaryKeyPrefix(), added.PrimaryKeyPrefix())
	require.NotEqual(t, first.PrimaryKeyPrefix(), promoted.PrimaryKeyPrefix())
	require.True(t, strings.HasPrefix(fromAdded.ciphertext, first.PrimaryKeyPrefix()))
	require.True(t, strings.HasPrefix(fromPromoted.ciphertext, promoted.PrimaryKeyPrefix()))
	require.Len(t, fromPromoted.ciphertext, len(fromFirst.ciphertext), "a ciphertext is as long with any key, so it fits its column")

	// The replica key moves only with the record of the replica generation, and a restore still has the one before
	moved := keys(t, security.KeySets{Primary: "2027A", Replica: "2027A"}, generations...)
	movedKeys, err := moved.ReplicaKeys("control")
	require.NoError(t, err)
	require.Len(t, movedKeys, 2)
	require.NotEqual(t, fromFirst.replicaKey, movedKeys[0])
	require.Equal(t, fromFirst.replicaKey, movedKeys[1])
	addedKeys, err := added.ReplicaKeys("control")
	require.NoError(t, err)
	require.Equal(t, []string{movedKeys[1], movedKeys[0]}, addedKeys, "the replica generation's key is first")
	require.Equal(t, fromFirst.mac, makeWith(t, moved).mac)
}

// KEY_SETS alone makes and reads byte for byte what it did before there were generations: these were made by the
// release before, from the development KEY_SETS
func TestKeySetsAloneIsAsBefore(t *testing.T) {
	sec := security.NewSecurityConfig(security.DevKeySets, consts.Production, "localhost", false)
	before := made{
		ciphertext: "AceG5Xpt0E15NQ4qfpq+tTolpBmISEVkGBbVb+HwUL0+3cmjN6E39z5pnyuOuAXz",
		jwt:        "eyJhbGciOiJIUzI1NiIsICJraWQiOiJNMGJSWFEifQ.eyJhdWQiOiJyZXBvcnQiLCAiaWF0IjoxNzk2NzkyNDY1LCAiaWF0X21zIjoxNzk2NzkyNDY1OTk2LCAiaXNzIjoic2l0ZWEiLCAic3ViIjoiY2xpbmljaWFuIn0.qAua9ulH1gacWqsXbZjoGGhtHvb0GbE0-5UcM54sWCk",
		mac:        "01605ae47e83a93dd43b187898095bdf8ee5a22dc4cbb17c937ce71eca08063ab469e937be",
		replicaKey: "PzbFiMw4VU4vJhb+dumtmocn7KCjW6bPE6T4Mon4/bg=",
	}
	backup, err := base64.StdEncoding.DecodeString("KLfkhVfJX56vMh1RdhteoGqjzs4yfaV+hTUDWg3xhOhV5WZpLI6W8PHchLC2OyOj45lMpXM267RzyC74pi05uQ==")
	require.NoError(t, err)
	before.backup = string(backup)

	now := makeWith(t, sec)
	require.Equal(t, before.mac, now.mac)
	require.Equal(t, before.replicaKey, now.replicaKey)
	require.Equal(t, "AceG5X", sec.PrimaryKeyPrefix())
	ciphertext, jwt, backupRead := reads(sec, before)
	require.Equal(t, []bool{true, true, true}, []bool{ciphertext, jwt, backupRead}, "ciphertext, JWT, backup")

	// And the same with a generation beside it
	generations := testutils.KeyGenerations(t, "2027A")
	for _, record := range []security.KeySets{{}, {Primary: "2027A"}} {
		with := keys(t, record, generations...)
		withMade := makeWith(t, with)
		require.Equal(t, before.mac, withMade.mac)
		require.Equal(t, before.replicaKey, withMade.replicaKey)
		ciphertext, jwt, backupRead = reads(with, before)
		require.Equal(t, []bool{true, true, true}, []bool{ciphertext, jwt, backupRead}, "ciphertext, JWT, backup")
	}
}

// The primary is the generation the control DB records, whatever the names of the others: one added with a name that
// sorts before it does not take its place. With nothing recorded it is KEY_SETS, whatever is added.
func TestAnAddedGenerationIsNeverThePrimary(t *testing.T) {
	generations := testutils.KeyGenerations(t, "2027A", "0000", "2026A")
	keySets, early, older, recorded := generations[0], generations[1], generations[2], generations[3]
	require.Equal(t, []string{"KEY_SETS", "0000", "2026A", "2027A"}, []string{keySets.Name, early.Name, older.Name, recorded.Name})

	record := security.KeySets{Primary: "2027A"}
	require.Equal(t, keys(t, record, keySets, recorded).PrimaryKeyPrefix(), keys(t, record, generations...).PrimaryKeyPrefix())
	require.Equal(t, keys(t, security.KeySets{}, keySets).PrimaryKeyPrefix(), keys(t, security.KeySets{}, generations...).PrimaryKeyPrefix())
}

// A generation the control DB records as the primary, or as the replica generation, and that is not in the
// environment, is refused by name, and the keys in use stay as they were: the server never does its job with another
func TestARecordedGenerationThatIsMissingIsRefused(t *testing.T) {
	generations := testutils.KeyGenerations(t, "2027A")
	sec := keys(t, security.KeySets{}, generations[0])
	prefix := sec.PrimaryKeyPrefix()
	for _, record := range []security.KeySets{{Primary: "2027A"}, {Replica: "2027A"}, {Primary: "KEY_SETS", Replica: "2028A"}} {
		err := sec.UseKeySets(generations[:1], record)
		missing := record.Primary + record.Replica
		if record.Primary == "KEY_SETS" {
			missing = record.Replica
		}
		require.ErrorContains(t, err, "KEY_SET_"+missing+" is not set")
		require.Equal(t, prefix, sec.PrimaryKeyPrefix())
	}
	require.NoError(t, sec.UseKeySets(generations[:1], security.KeySets{Primary: "KEY_SETS", Replica: "KEY_SETS"}), "KEY_SETS by its name")
	require.ErrorContains(t, sec.UseKeySets(generations[1:], security.KeySets{}), "KEY_SETS is not set")
}

// server_settings.key_sets_json reads as nothing recorded when {}, and ignores a field a later release adds
func TestParseKeySets(t *testing.T) {
	record, err := security.ParseKeySets(`{}`)
	require.NoError(t, err)
	require.Equal(t, security.KeySets{}, record)
	record, err = security.ParseKeySets(`{"primary": "2027A", "replica": "KEY_SETS", "disabled": ["2026A"], "later": {"a": 1},
		"migrations": {"2026A": {"secrets_done_at": 5, "backups_after": "sitea", "later": true}}}`)
	require.NoError(t, err)
	require.Equal(t, security.KeySets{Primary: "2027A", Replica: "KEY_SETS", Disabled: []string{"2026A"},
		Migrations: map[string]security.KeySetMigration{"2026A": {SecretsDoneAt: 5, BackupsAfter: "sitea"}}}, record)
	_, err = security.ParseKeySets(`not JSON`)
	require.Error(t, err)

	// The column's limit holds 16 generations with the longest names, each disabled and wholly migrated
	full := security.KeySets{Primary: strings.Repeat("P", 32), Replica: strings.Repeat("R", 32), Migrations: map[string]security.KeySetMigration{}}
	for i := range 16 {
		name := fmt.Sprintf("%032d", i)
		full.Disabled = append(full.Disabled, name)
		full.Migrations[name] = security.KeySetMigration{SecretsDoneAt: 253402300799999, BackupsAfter: strings.Repeat("s", 64),
			BackupsDoneAt: 253402300799999, ReplicaDoneAt: 253402300799999, VerifiedAt: 253402300799999}
	}
	encoded, err := json.Marshal(full)
	require.NoError(t, err)
	require.Less(t, len(encoded), 16384/3, "with twice as much room again for what later releases add")
}

// newValue is the value of a new KEY_SET_<NAME>
func newValue(t *testing.T) string {
	t.Helper()
	generation, err := security.NewGeneration("NEW")
	require.NoError(t, err)
	value, err := generation.Encode()
	require.NoError(t, err)
	return value
}

// changed is a KEY_SET_<NAME> value after change has changed its JSON
func changed(t *testing.T, value string, change func(generation map[string]any, keys map[string]any)) string {
	t.Helper()
	raw, err := base64.RawURLEncoding.DecodeString(value)
	require.NoError(t, err)
	generation := map[string]any{}
	require.NoError(t, json.Unmarshal(raw, &generation))
	change(generation, generation["keys"].(map[string]any))
	raw, err = json.Marshal(generation)
	require.NoError(t, err)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// withKeyID is a base64 key set with one key, with its key's ID changed
func withKeyID(t *testing.T, rawKeySet string, id func(uint32) uint32) string {
	t.Helper()
	raw, err := base64.RawStdEncoding.DecodeString(rawKeySet)
	require.NoError(t, err)
	keySet := &tinkpb.Keyset{}
	require.NoError(t, proto.Unmarshal(raw, keySet))
	keySet.PrimaryKeyId = id(keySet.PrimaryKeyId)
	keySet.Key[0].KeyId = keySet.PrimaryKeyId
	raw, err = proto.Marshal(keySet)
	require.NoError(t, err)
	return base64.RawStdEncoding.EncodeToString(raw)
}

// A KEY_SET_<NAME> made by cmd/keysets/create_keysets.go is one word of the URL base64 alphabet, and is read
func TestNewGenerationIsRead(t *testing.T) {
	value := newValue(t)
	require.Regexp(t, regexp.MustCompile(`^[A-Za-z0-9_-]+$`), value)
	generations, err := security.ReadGenerations(security.DevKeySets, map[string]string{"2027A": value, "2026_B": newValue(t)})
	require.NoError(t, err)
	require.Len(t, generations, 3)
	require.Equal(t, []string{"KEY_SETS", "KEY_SET_2026_B", "KEY_SET_2027A"}, []string{generations[0].EnvVar(), generations[1].EnvVar(), generations[2].EnvVar()})
	for _, name := range []string{"", "2027a", "KEY_SETS", strings.Repeat("A", 33)} {
		_, err := security.NewGeneration(name)
		require.Error(t, err, name)
	}
}

// Keys that cannot be used are refused at the start, by the name of the variable that is wrong, and the error holds
// nothing of any value
func TestReadGenerationsRefusesBadKeys(t *testing.T) {
	good, other := newValue(t), newValue(t)
	devKeySets := strings.Split(security.DevKeySets, ",")
	require.NotContains(t, good+other, strings.Repeat("-", 24)) // so the check for key material below finds them
	twoKeys := func() string {
		handle, err := keyset.NewHandle(aead.AES256GCMKeyTemplate())
		require.NoError(t, err)
		manager := keyset.NewManagerFromHandle(handle)
		_, err = manager.Add(aead.AES256GCMKeyTemplate())
		require.NoError(t, err)
		handle, err = manager.Handle()
		require.NoError(t, err)
		written := new(bytes.Buffer)
		require.NoError(t, insecurecleartextkeyset.Write(handle, keyset.NewBinaryWriter(written)))
		return base64.RawStdEncoding.EncodeToString(written.Bytes())
	}()
	sameIDs := changed(t, other, func(_, keys map[string]any) { keys["jwt"] = changed0(t, good, "jwt") })
	nearID := changed(t, other, func(_, keys map[string]any) {
		keys["encryption"] = withKeyID(t, devKeySets[0], func(id uint32) uint32 { return id ^ 1 })
	})
	many := map[string]string{}
	for i := range 17 {
		many[fmt.Sprintf("G%d", i)] = good
	}

	tests := []struct {
		name     string
		keySets  string
		named    map[string]string
		wantErrs []string
	}{
		{"no KEY_SETS", "", map[string]string{"2027A": good}, []string{"KEY_SETS cannot be read: KEY_SETS is not set"}},
		{"KEY_SETS cut short", security.DevKeySets[:len(security.DevKeySets)-20], nil, []string{"KEY_SETS cannot be read"}},
		{"KEY_SETS with three key sets", strings.Join(devKeySets[:3], ","), nil, []string{"KEY_SETS cannot be read: invalid number of key sets provided: 3"}},
		{"a name in lower case", security.DevKeySets, map[string]string{"2027a": good}, []string{"KEY_SET_2027a cannot be read", "A-Z, 0-9 and _"}},
		{"a name that is too long", security.DevKeySets, map[string]string{strings.Repeat("A", 33): good}, []string{"KEY_SET_" + strings.Repeat("A", 33) + " cannot be read"}},
		{"no name", security.DevKeySets, map[string]string{"": good}, []string{"KEY_SET_ cannot be read"}},
		{"the name of KEY_SETS", security.DevKeySets, map[string]string{"KEY_SETS": good}, []string{"KEY_SET_KEY_SETS cannot be read", "not KEY_SETS"}},
		{"an empty value", security.DevKeySets, map[string]string{"2027A": ""}, []string{"KEY_SET_2027A cannot be read: it is empty"}},
		{"a value cut short", security.DevKeySets, map[string]string{"2027A": good[:len(good)-21]}, []string{"KEY_SET_2027A cannot be read", "cut short"}},
		{"a value that is not base64", security.DevKeySets, map[string]string{"2027A": "not base64!"}, []string{"KEY_SET_2027A cannot be read"}},
		{"a value that is not a generation", security.DevKeySets, map[string]string{"2027A": base64.RawURLEncoding.EncodeToString([]byte("hello"))}, []string{"KEY_SET_2027A cannot be read"}},
		{"the value of KEY_SETS", security.DevKeySets, map[string]string{"2027A": security.DevKeySets}, []string{"KEY_SET_2027A cannot be read"}},
		{"a version of a later release", security.DevKeySets, map[string]string{"2027A": changed(t, good, func(g, _ map[string]any) { g["version"] = 2 })},
			[]string{"KEY_SET_2027A cannot be read: it has version 2"}},
		{"an unknown job", security.DevKeySets, map[string]string{"2027A": changed(t, good, func(_, keys map[string]any) { keys["index"] = keys["replica"] })},
			[]string{`KEY_SET_2027A cannot be read: it has a key for the unknown job "index"`}},
		{"a missing job", security.DevKeySets, map[string]string{"2027A": changed(t, good, func(_, keys map[string]any) { delete(keys, "replica") })},
			[]string{"KEY_SET_2027A cannot be read: it has no replica key"}},
		{"a key of the wrong type for its job", security.DevKeySets, map[string]string{"2027A": changed(t, good, func(_, keys map[string]any) {
			keys["encryption"], keys["replica"] = keys["replica"], keys["encryption"]
		})},
			[]string{"KEY_SET_2027A cannot be read: its encryption key is of the wrong type for that job"}},
		{"a key that cannot be read", security.DevKeySets, map[string]string{"2027A": changed(t, good, func(_, keys map[string]any) { keys["file"] = "AAAA" })},
			[]string{"KEY_SET_2027A cannot be read: its file key cannot be read"}},
		{"two keys for a job", security.DevKeySets, map[string]string{"2027A": changed(t, good, func(_, keys map[string]any) { keys["encryption"] = twoKeys })},
			[]string{"KEY_SET_2027A cannot be read: it must have one enabled encryption key"}},
		{"one value under two names", security.DevKeySets, map[string]string{"2027A": good, "2028A": good},
			[]string{"KEY_SET_2027A and KEY_SET_2028A have", "keys with the same Tink key ID: make the generation 2028A again"}},
		{"a key ID of another generation", security.DevKeySets, map[string]string{"2027A": good, "2028A": sameIDs},
			[]string{"KEY_SET_2027A and KEY_SET_2028A have jwt keys with the same Tink key ID: make the generation 2028A again"}},
		{"a key ID of KEY_SETS", security.DevKeySets, map[string]string{"2027A": changed(t, good, func(_, keys map[string]any) { keys["encryption"] = devKeySets[0] })},
			[]string{"KEY_SETS and KEY_SET_2027A have encryption keys with the same Tink key ID: make the generation 2027A again"}},
		{"a key ID that starts ciphertexts as KEY_SETS' does", security.DevKeySets, map[string]string{"2027A": nearID},
			[]string{"KEY_SETS and KEY_SET_2027A have encryption keys with the same Tink key ID"}},
		{"too many", security.DevKeySets, many, []string{"17 KEY_SET_<NAME> variables", "at most 16"}},
	}
	keyMaterial := regexp.MustCompile(`[A-Za-z0-9+_-]{24,}`)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := security.ReadGenerations(tt.keySets, tt.named)
			require.Error(t, err)
			for _, want := range tt.wantErrs {
				require.ErrorContains(t, err, want)
			}
			if !strings.Contains(tt.name, "too long") {
				require.NotRegexp(t, keyMaterial, err.Error(), "no key material")
			}
			for _, value := range tt.named {
				if len(value) > 20 {
					require.NotContains(t, err.Error(), value[:20])
				}
			}
		})
	}
}

// changed0 is the base64 key set of a job in a KEY_SET_<NAME> value
func changed0(t *testing.T, value, job string) string {
	var keySet string
	changed(t, value, func(_, keys map[string]any) { keySet = keys[job].(string) })
	return keySet
}

// The public development keys are found in a KEY_SET_<NAME> too, so a server outside development and test refuses them
func TestUsesDevKeySetsInAGeneration(t *testing.T) {
	good := newValue(t)
	require.False(t, security.UsesDevKeySets("", map[string]string{"2027A": good}))
	withDevKey := changed(t, good, func(_, keys map[string]any) { keys["encryption"] = strings.Split(security.DevKeySets, ",")[0] })
	require.True(t, security.UsesDevKeySets("", map[string]string{"2027A": withDevKey}))
	require.True(t, security.UsesDevKeySets(security.DevKeySets, nil))
}
