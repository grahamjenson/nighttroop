package security

import (
	"bytes"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/tink-crypto/tink-go/v2/insecurecleartextkeyset"
	"github.com/tink-crypto/tink-go/v2/keyset"
	"github.com/tink-crypto/tink-go/v2/tink"
)

// UsesDevKeySets is whether any key of KEY_SETS or of a KEY_SET_<NAME> in named is one of DevKeySets', even in a
// key set of its own
func UsesDevKeySets(keySetsRaw string, named map[string]string) bool {
	devKeys := keyValues(DevKeySets, nil)
	for value := range keyValues(keySetsRaw, named) {
		if devKeys[value] {
			return true
		}
	}
	return false
}

// keyValues are the key data of every key in KEY_SETS' comma separated key sets and in each KEY_SET_<NAME> of
// named, leaving out any that cannot be read
func keyValues(keySetsRaw string, named map[string]string) map[string]bool {
	handles := []*keyset.Handle{}
	for _, rawKeySet := range strings.Split(keySetsRaw, ",") {
		if handle, err := readKeySetFromBase64(rawKeySet); err == nil {
			handles = append(handles, handle)
		}
	}
	for name, value := range named {
		if g, err := readGeneration(name, value); err == nil {
			handles = slices.AppendSeq(handles, maps.Values(g.keys))
		}
	}
	values := map[string]bool{}
	for _, handle := range handles {
		for _, key := range insecurecleartextkeyset.KeysetMaterial(handle).GetKey() {
			values[string(key.GetKeyData().GetValue())] = true
		}
	}
	return values
}

func readKeySetFromBase64(rawKeySet string) (*keyset.Handle, error) {
	// 1. Decode the Base64 string to binary
	keySetBytes, err := base64.RawStdEncoding.DecodeString(rawKeySet)
	if err != nil {
		return nil, fmt.Errorf("failed to decode base64 keyset: %w", err)
	}

	reader := keyset.NewBinaryReader(bytes.NewBuffer(keySetBytes))

	// 2. Read the keyset into a handle
	// Use insecurecleartextkeyset because the keys are currently unencrypted strings.
	handle, err := insecurecleartextkeyset.Read(reader)
	if err != nil {
		return nil, fmt.Errorf("failed to read keyset: %w", err)
	}

	return handle, nil
}

// //
// Encryption Methods
// //

// Purpose is what a ciphertext is, bound into it with its site, so it decrypts only as that, for that site: one
// site's Dexcom password cannot be copied in as another's, or as a TOTP secret
type Purpose string

const (
	PurposeConnector       Purpose = "connector" // a connector's URL or username, and its password
	PurposeTOTP            Purpose = "totp"
	PurposePushSecret      Purpose = "push_secret"
	PurposePushToken       Purpose = "push_token"
	PurposeNightscoutToken Purpose = "nightscout_token"
	PurposeWelcomePasskey  Purpose = "welcome_passkey"
	PurposeNightscoutHost  Purpose = "nightscout_host" // a MAC of a Nightscout connector's host
	PurposeSiteEmail       Purpose = "site_email"
	PurposeControlEmail    Purpose = "control_email"
)

func associatedData(purpose Purpose, siteID string) []byte {
	return []byte(string(purpose) + "|" + siteID)
}

// EncryptFor encrypts plaintext for its purpose and site, "" where it has none, as a control admin's TOTP secret
func (config *SecurityConfig) EncryptFor(purpose Purpose, siteID, plaintext string) (string, error) {
	ciphertext, err := config.keys.Load().aeadEnc.Encrypt([]byte(plaintext), associatedData(purpose, siteID))
	if err != nil {
		return "", fmt.Errorf("failed to encrypt: %w", err)
	}
	return base64.RawStdEncoding.EncodeToString(ciphertext), nil
}

// MACFor is a MAC of the data for its purpose, as hex: the same data gives the same MAC for ever, so equal values can
// be found without keeping them. It is made with the index key, which is KEY_SETS' whichever generation is primary.
func (config *SecurityConfig) MACFor(purpose Purpose, data string) (string, error) {
	tag, err := config.keys.Load().index.ComputeMAC(associatedData(purpose, data))
	if err != nil {
		return "", fmt.Errorf("failed to compute MAC: %w", err)
	}
	return hex.EncodeToString(tag), nil
}

// DecryptFor decrypts what EncryptFor encrypted for the purpose and site, and nothing else
func (config *SecurityConfig) DecryptFor(purpose Purpose, siteID, ciphertext string) (string, error) {
	ciphertextBytes, err := base64.RawStdEncoding.DecodeString(ciphertext)
	if err != nil {
		return "", fmt.Errorf("failed to decode base64 ciphertext: %w", err)
	}
	plaintext, err := config.keys.Load().aeadEnc.Decrypt(ciphertextBytes, associatedData(purpose, siteID))
	if err != nil {
		return "", fmt.Errorf("failed to decrypt: %w", err)
	}
	return string(plaintext), nil
}

// backupAssociatedData binds a backup to its object key without its host name, so a bucket copied to another host
// still restores, but one site batch's archive cannot be put at another's key
func backupAssociatedData(objectKey string) []byte {
	_, path, _ := strings.Cut(objectKey, "/")
	return []byte("backup|" + path)
}

// EncryptingWriterFor encrypts a backup to be kept at the object key
func (config *SecurityConfig) EncryptingWriterFor(writer io.Writer, objectKey string) (io.WriteCloser, error) {
	return config.keys.Load().streamEnc.NewEncryptingWriter(writer, backupAssociatedData(objectKey))
}

// DecryptingReaderFor decrypts a backup kept at the object key, and no other
func (config *SecurityConfig) DecryptingReaderFor(reader io.Reader, objectKey string) (io.Reader, error) {
	return config.keys.Load().streamEnc.NewDecryptingReader(reader, backupAssociatedData(objectKey))
}

// PrimaryDecryptingReaderFor decrypts a backup kept at the object key only with the primary generation's key: one it
// reads needs no other generation
func (config *SecurityConfig) PrimaryDecryptingReaderFor(reader io.Reader, objectKey string) (io.Reader, error) {
	return config.keys.Load().primaryStream.NewDecryptingReader(reader, backupAssociatedData(objectKey))
}

// ReplicaKey is the base64 SSE-C key of the replica of the DB with name, such as "control": an HMAC-SHA256 of its
// name with the replica generation's replica key. It is sent to S3 with each request, so it is never a key that
// encrypts anything here. Another generation makes another key, which cannot read the replica.
func (config *SecurityConfig) ReplicaKey(name string) (string, error) {
	return replicaKey(config.keys.Load().replicaMACs[0], name)
}

// ReplicaKeys are ReplicaKey, then the key each other generation makes. A restore tries each: which generation the
// replica is encrypted with is recorded in the control DB, which is what is restored.
func (config *SecurityConfig) ReplicaKeys(name string) ([]string, error) {
	keys := []string{}
	for _, replicaMAC := range config.keys.Load().replicaMACs {
		key, err := replicaKey(replicaMAC, name)
		if err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, nil
}

func replicaKey(replicaMAC tink.MAC, name string) (string, error) {
	tag, err := replicaMAC.ComputeMAC([]byte("nighttroop litestream sse-c v1:" + name))
	if err != nil {
		return "", fmt.Errorf("failed to compute the replica key: %w", err)
	}
	// Tink puts a 5 byte prefix naming the key before a tag, but for a raw key
	if len(tag) == 5+sha256.Size {
		tag = tag[5:]
	}
	if len(tag) != sha256.Size {
		if tag, err = hkdf.Key(sha256.New, tag, nil, "nighttroop litestream sse-c v1", sha256.Size); err != nil {
			return "", err
		}
	}
	return base64.StdEncoding.EncodeToString(tag), nil
}
