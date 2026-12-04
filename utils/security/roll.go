package security

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/tink-crypto/tink-go/v2/aead"
	"github.com/tink-crypto/tink-go/v2/insecurecleartextkeyset"
	"github.com/tink-crypto/tink-go/v2/jwt"
	"github.com/tink-crypto/tink-go/v2/keyset"
	tinkpb "github.com/tink-crypto/tink-go/v2/proto/tink_go_proto"
	"github.com/tink-crypto/tink-go/v2/streamingaead"
)

// RollKeySets is the comma separated key sets with a new key in the encryption, file and JWT key sets, each its key
// set's primary key: it encrypts and signs, and the keys before it still decrypt and verify. The MAC key set is not
// changed, as its primary key makes the control DB's replica key and the Nightscout host MACs, which cannot be moved.
// See docs/deploy/roll_keys.md#key-uses
func RollKeySets(keySetsRaw string) (string, error) {
	templates := []*tinkpb.KeyTemplate{aead.AES256GCMKeyTemplate(), streamingaead.AES256GCMHKDF4KBKeyTemplate(), jwt.HS256Template()}
	return changeKeySets(keySetsRaw, func(i int, manager *keyset.Manager, _ *keyset.Handle) error {
		if i >= len(templates) {
			return nil
		}
		id, err := manager.Add(templates[i])
		if err != nil {
			return err
		}
		return manager.SetPrimary(id)
	})
}

// DropOldKeySets is the comma separated key sets with only the primary key in the encryption and JWT key sets: what
// the keys before it encrypted or signed can no longer be read. The file key set keeps every key, as a site not
// written to since keeps the backup an older key encrypted.
func DropOldKeySets(keySetsRaw string) (string, error) {
	return changeKeySets(keySetsRaw, func(i int, manager *keyset.Manager, handle *keyset.Handle) error {
		if i != 0 && i != 2 {
			return nil
		}
		info := handle.KeysetInfo()
		for _, key := range info.GetKeyInfo() {
			if key.GetKeyId() == info.GetPrimaryKeyId() {
				continue
			}
			if err := manager.Delete(key.GetKeyId()); err != nil {
				return err
			}
		}
		return nil
	})
}

// changeKeySets is the comma separated key sets after change has changed each, by its place: encryption, file, JWT, MAC
func changeKeySets(keySetsRaw string, change func(i int, manager *keyset.Manager, handle *keyset.Handle) error) (string, error) {
	if err := (&SecurityConfig{}).ConfigCreateEncryptionKeys(keySetsRaw); err != nil {
		return "", err
	}
	rawKeySets := strings.Split(keySetsRaw, ",")
	for i, rawKeySet := range rawKeySets {
		handle, err := readKeySetFromBase64(rawKeySet)
		if err != nil {
			return "", err
		}
		manager := keyset.NewManagerFromHandle(handle)
		if err := change(i, manager, handle); err != nil {
			return "", fmt.Errorf("cannot change key set %d: %w", i+1, err)
		}
		if handle, err = manager.Handle(); err != nil {
			return "", err
		}
		written := new(bytes.Buffer)
		if err := insecurecleartextkeyset.Write(handle, keyset.NewBinaryWriter(written)); err != nil {
			return "", err
		}
		rawKeySets[i] = base64.RawStdEncoding.EncodeToString(written.Bytes())
	}
	return strings.Join(rawKeySets, ","), nil
}

// PrimaryKeyPrefix is how every ciphertext EncryptFor makes starts while the encryption key set's primary key is the
// same: Tink's start byte and the key's ID, as far as whole base64 characters hold them. A ciphertext that starts with
// anything else is encrypted with an older key, or one the key set does not have.
func (config *SecurityConfig) PrimaryKeyPrefix() string {
	id := config.EncryptionKeySet.KeysetInfo().GetPrimaryKeyId()
	return base64.RawStdEncoding.EncodeToString([]byte{1, byte(id >> 24), byte(id >> 16), byte(id >> 8), byte(id)})[:6]
}
