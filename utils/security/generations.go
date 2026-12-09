package security

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/golang-lru/v2/expirable"
	"github.com/tink-crypto/tink-go/v2/aead"
	"github.com/tink-crypto/tink-go/v2/insecurecleartextkeyset"
	"github.com/tink-crypto/tink-go/v2/jwt"
	"github.com/tink-crypto/tink-go/v2/keyset"
	"github.com/tink-crypto/tink-go/v2/mac"
	tinkpb "github.com/tink-crypto/tink-go/v2/proto/tink_go_proto"
	"github.com/tink-crypto/tink-go/v2/streamingaead"

	"nighttroop.t1d.nz/utils/consts"
)

// The jobs a key does. A generation of keys has one key for each job, made together.
const (
	JobEncryption = "encryption" // AEAD: the secrets in the control DB, Nightscout tokens (EncryptFor)
	JobFile       = "file"       // streaming AEAD: the backups and archives in S3
	JobJWT        = "jwt"        // signs each sign in
	JobIndex      = "index"      // MAC: the lookup hashes of stored values (MACFor). Only KEY_SETS has one, as they never move.
	JobReplica    = "replica"    // MAC: makes the SSE-C key of the control DB's replica (ReplicaKey)
)

// FirstGeneration is the name of the generation that KEY_SETS is: every server has it, and most have no other. It is
// the primary and the replica generation until the control DB records another, and always has the index key.
const FirstGeneration = consts.KEY_SETS_ENV_KEY

// maxGenerations is how many KEY_SET_<NAME> a server reads, so the record of them fits server_settings.key_sets_json
const maxGenerations = 16

// generationVersion is the format of a KEY_SET_<NAME> value: base64 (URL alphabet, no padding, so it is one word in a
// shell or a .env file) of the JSON {"version": 1, "keys": {<job>: <base64 of a Tink key set with one key>}}
const generationVersion = 1

// generationJobs are the jobs a KEY_SET_<NAME> has a key for, and the template its key is made from. It has no index
// key: lookup hashes are always made with KEY_SETS'.
var generationJobs = map[string]*tinkpb.KeyTemplate{
	JobEncryption: aead.AES256GCMKeyTemplate(),
	JobFile:       streamingaead.AES256GCMHKDF4KBKeyTemplate(),
	JobJWT:        jwt.HS256Template(),
	JobReplica:    mac.HMACSHA256Tag256KeyTemplate(),
}

var generationName = regexp.MustCompile(`^[A-Z0-9_]{1,32}$`)

// Generation is one generation of keys: KEY_SETS, or one KEY_SET_<NAME> added to roll the keys
type Generation struct {
	Name string
	keys map[string]*keyset.Handle // by job
}

// EnvVar is the variable the generation is read from
func (g *Generation) EnvVar() string {
	return envVarOf(g.Name)
}

func envVarOf(name string) string {
	if name == FirstGeneration {
		return consts.KEY_SETS_ENV_KEY
	}
	return consts.KEY_SET_ENV_PREFIX + name
}

type generationJSON struct {
	Version int               `json:"version"`
	Keys    map[string]string `json:"keys"`
}

// NewGeneration is a generation with name and new keys, for cmd/keysets/create_keysets.go
func NewGeneration(name string) (*Generation, error) {
	if !generationName.MatchString(name) || name == FirstGeneration {
		return nil, fmt.Errorf("a generation's name is 1 to 32 of A-Z, 0-9 and _, and not %s", FirstGeneration)
	}
	g := &Generation{Name: name, keys: map[string]*keyset.Handle{}}
	for job, template := range generationJobs {
		handle, err := keyset.NewHandle(template)
		if err != nil {
			return nil, err
		}
		g.keys[job] = handle
	}
	return g, nil
}

// Encode is the value of the generation's KEY_SET_<NAME>
func (g *Generation) Encode() (string, error) {
	encoded := generationJSON{Version: generationVersion, Keys: map[string]string{}}
	for job, handle := range g.keys {
		written := new(bytes.Buffer)
		if err := insecurecleartextkeyset.Write(handle, keyset.NewBinaryWriter(written)); err != nil {
			return "", err
		}
		encoded.Keys[job] = base64.RawStdEncoding.EncodeToString(written.Bytes())
	}
	raw, err := json.Marshal(encoded)
	return base64.RawURLEncoding.EncodeToString(raw), err
}

// readGeneration reads the value of KEY_SET_<name>. Its errors say what is wrong and never hold any of the value.
func readGeneration(name, value string) (*Generation, error) {
	if !generationName.MatchString(name) || name == FirstGeneration {
		return nil, fmt.Errorf("the name after %s must be 1 to 32 of A-Z, 0-9 and _, and not %s", consts.KEY_SET_ENV_PREFIX, FirstGeneration)
	}
	if value == "" {
		return nil, fmt.Errorf("it is empty")
	}
	raw, err := base64.RawURLEncoding.DecodeString(value)
	var decoded generationJSON
	if err != nil || json.Unmarshal(raw, &decoded) != nil {
		return nil, fmt.Errorf("it is not a value that cmd/keysets/create_keysets.go made, or it is cut short")
	}
	if decoded.Version != generationVersion {
		return nil, fmt.Errorf("it has version %d, and this release reads version %d", decoded.Version, generationVersion)
	}
	g := &Generation{Name: name, keys: map[string]*keyset.Handle{}}
	for _, job := range slices.Sorted(maps.Keys(decoded.Keys)) {
		template, known := generationJobs[job]
		if !known {
			return nil, fmt.Errorf("it has a key for the unknown job %q", job)
		}
		handle, err := readKeySetFromBase64(decoded.Keys[job])
		if err != nil {
			return nil, fmt.Errorf("its %s key cannot be read", job)
		}
		keys := handle.KeysetInfo().GetKeyInfo()
		if len(keys) != 1 || keys[0].GetStatus() != tinkpb.KeyStatusType_ENABLED {
			return nil, fmt.Errorf("it must have one enabled %s key", job)
		}
		if keys[0].GetTypeUrl() != template.GetTypeUrl() || keys[0].GetOutputPrefixType() != template.GetOutputPrefixType() {
			return nil, fmt.Errorf("its %s key is of the wrong type for that job", job)
		}
		g.keys[job] = handle
	}
	for _, job := range slices.Sorted(maps.Keys(generationJobs)) {
		if g.keys[job] == nil {
			return nil, fmt.Errorf("it has no %s key", job)
		}
	}
	return g, nil
}

// readFirstGeneration reads KEY_SETS: four key sets, base64 encoded and comma separated, in the order encryption, file,
// JWT, MAC. Its MAC key set does two jobs, index and replica. A key set can hold more than one key, as one rolled
// before there were generations does: its primary key is the generation's.
func readFirstGeneration(keySetsRaw string) (*Generation, error) {
	if keySetsRaw == "" {
		return nil, fmt.Errorf("%s is not set", consts.KEY_SETS_ENV_KEY)
	}
	rawKeySets := strings.Split(keySetsRaw, ",")
	if len(rawKeySets) != 4 {
		return nil, fmt.Errorf("invalid number of key sets provided: %d", len(rawKeySets))
	}
	g := &Generation{Name: FirstGeneration, keys: map[string]*keyset.Handle{}}
	for i, job := range []string{JobEncryption, JobFile, JobJWT, JobIndex} {
		handle, err := readKeySetFromBase64(rawKeySets[i])
		if err != nil {
			return nil, fmt.Errorf("failed to read %s key set: %w", job, err)
		}
		g.keys[job] = handle
	}
	g.keys[JobReplica] = g.keys[JobIndex]
	return g, nil
}

// ReadGenerations are the server's generations of keys: KEY_SETS, which must be there, then each KEY_SET_<NAME> of
// named, by name. An error names the variable that is wrong, holds none of its value, and stops the start.
func ReadGenerations(keySetsRaw string, named map[string]string) ([]*Generation, error) {
	first, err := readFirstGeneration(keySetsRaw)
	if err != nil {
		return nil, fmt.Errorf("%s cannot be read: %w", consts.KEY_SETS_ENV_KEY, err)
	}
	if len(named) > maxGenerations {
		return nil, fmt.Errorf("there are %d %s<NAME> variables, and the server reads at most %d", len(named), consts.KEY_SET_ENV_PREFIX, maxGenerations)
	}
	generations := []*Generation{first}
	for _, name := range slices.Sorted(maps.Keys(named)) {
		g, err := readGeneration(name, named[name])
		if err != nil {
			return nil, fmt.Errorf("%s%s cannot be read: %w", consts.KEY_SET_ENV_PREFIX, name, err)
		}
		generations = append(generations, g)
	}
	// Tink finds a ciphertext's key by the key's ID, which starts the ciphertext, so two keys of one job with one ID
	// cannot be told apart. IDs are random, so a new generation gets another. The last 4 bits are left out, as
	// PrimaryKeyPrefix cannot hold them.
	for job := range generationJobs {
		ids := map[uint32]string{}
		for _, g := range generations {
			for _, key := range g.keys[job].KeysetInfo().GetKeyInfo() {
				if other, taken := ids[key.GetKeyId()>>4]; taken && other != g.Name {
					return nil, fmt.Errorf("%s and %s have %s keys with the same Tink key ID: make the generation %s again with cmd/keysets/create_keysets.go",
						envVarOf(other), g.EnvVar(), job, g.Name)
				}
				ids[key.GetKeyId()>>4] = g.Name
			}
		}
	}
	if err := (&SecurityConfig{}).UseKeySets(generations, KeySets{}); err != nil {
		return nil, fmt.Errorf("%s cannot be read: %w", consts.KEY_SETS_ENV_KEY, err)
	}
	return generations, nil
}

// KeySets is server_settings.key_sets_json: which generation of keys does each job that one generation does at a
// time, and how far the move to a new generation is. {} is a server that never rolled its keys: KEY_SETS does all.
// It is not in the environment, so adding a KEY_SET_<NAME> changes nothing until a control admin promotes it.
// A field a later release adds is ignored by this one. The index key is not here: it is always KEY_SETS'.
type KeySets struct {
	// Primary is the generation that encrypts and signs; every generation decrypts and verifies. "" is KEY_SETS.
	Primary string `json:"primary,omitempty"`
	// Replica is the generation whose key S3 encrypts the control DB's replica with. "" is KEY_SETS.
	Replica string `json:"replica,omitempty"`
	// Disabled are the generations no longer read, before their variables are removed. One is not promoted. No
	// release writes it yet.
	Disabled []string `json:"disabled,omitempty"`
	// Migrations is how far what each generation encrypted has moved to the primary. No release writes it yet.
	Migrations map[string]KeySetMigration `json:"migrations,omitempty"`
}

// KeySetMigration is how far what one generation encrypted has moved to the primary generation, times in milliseconds
type KeySetMigration struct {
	SecretsDoneAt int64  `json:"secrets_done_at,omitempty"` // every stored secret is encrypted again
	BackupsAfter  string `json:"backups_after,omitempty"`   // the last site whose backup is written again
	BackupsDoneAt int64  `json:"backups_done_at,omitempty"` // every backup and archive is written again
	ReplicaDoneAt int64  `json:"replica_done_at,omitempty"` // the control DB's replica is copied to the new key
	VerifiedAt    int64  `json:"verified_at,omitempty"`     // nothing was found that only this generation reads
}

// KeyMigration is one move of stored secrets, or of backups in S3, to the primary generation since the server started,
// which is also its event's attributes
type KeyMigration struct {
	By string `json:"by"`
	// Scope is whose secrets it moves: "control", those of no site, "site", those of Site, or "sites", those of each
	// site that has some to move, a site at a time. Or whose backup: "backup", that of Site, or "backups", that of
	// each site. Moved is then how many backups it wrote again, and From is empty: a backup does not say its key.
	Scope string `json:"scope"`
	Site  string `json:"site,omitempty"`
	// From are the generations that had stored secrets to move, and To the primary generation when it started
	From string `json:"from"`
	To   string `json:"to"`
	// Moved is how many stored secrets it encrypted again, of SitesDone of its Sites, so far while Running
	Moved     int  `json:"moved"`
	Sites     int  `json:"sites"`
	SitesDone int  `json:"sites_done"`
	Running   bool `json:"running,omitempty"`
	// Stopped is whether it ended before it read every secret: the primary changed, or an error that the log has
	Stopped bool `json:"stopped,omitempty"`
}

// ParseKeySets reads server_settings.key_sets_json
func ParseKeySets(raw string) (KeySets, error) {
	var record KeySets
	err := json.Unmarshal([]byte(raw), &record)
	return record, err
}

// chosen is the generation the record names for a job, or KEY_SETS when it names none. A named generation that is
// not in the environment is an error: the server must never quietly do its job with another key.
func chosen(generations []*Generation, name, job string) (*Generation, error) {
	if len(generations) == 0 || generations[0].Name != FirstGeneration {
		return nil, fmt.Errorf("%s is not set", consts.KEY_SETS_ENV_KEY)
	}
	if name == "" {
		return generations[0], nil
	}
	for _, g := range generations {
		if g.Name == name {
			return g, nil
		}
	}
	return nil, fmt.Errorf("the control DB records %s as the %s generation of keys, and %s is not set: set it again from the password manager",
		name, job, envVarOf(name))
}

// mergedKeySet is one key set with every generation's keys for the job, so each decrypts and verifies, and the
// primary generation's key as its primary key, so that one encrypts and signs
func mergedKeySet(generations []*Generation, primary *Generation, job string) (*keyset.Handle, error) {
	merged := &tinkpb.Keyset{PrimaryKeyId: primary.keys[job].KeysetInfo().GetPrimaryKeyId()}
	for _, g := range generations {
		merged.Key = append(merged.Key, insecurecleartextkeyset.KeysetMaterial(g.keys[job]).GetKey()...)
	}
	return insecurecleartextkeyset.Read(&keyset.MemReaderWriter{Keyset: merged})
}

// Generations are the generations of keys the server has, KEY_SETS first
func (config *SecurityConfig) Generations() []*Generation {
	return config.keys.Load().generations
}

// InUse are the generations of keys the server has, KEY_SETS first, and which of them is the primary and which the
// replica generation now, read together
func (config *SecurityConfig) InUse() (generations []*Generation, primary, replica *Generation) {
	k := config.keys.Load()
	return k.generations, k.primary, k.replica
}

// UseKeySets makes the server's keys from its generations and the control DB's record of which is the primary and
// which the replica generation. It changes nothing when they are the ones in use. It makes the keys apart and swaps
// them in all at once, so it is safe while requests use the keys: each sees the keys of before or of after, never
// some of each. Two calls at once are not ordered, so a promote makes its calls one at a time (db.PromoteKeySet).
func (config *SecurityConfig) UseKeySets(generations []*Generation, record KeySets) error {
	primary, err := chosen(generations, record.Primary, "primary")
	if err != nil {
		return err
	}
	replica, err := chosen(generations, record.Replica, "replica")
	if err != nil {
		return err
	}
	old := config.keys.Load()
	sameGenerations := old != nil && slices.Equal(old.generations, generations)
	if sameGenerations && old.primary == primary && old.replica == replica {
		return nil
	}

	k := &keys{generations: generations, primary: primary, replica: replica}
	if k.encKeySet, err = mergedKeySet(generations, primary, JobEncryption); err != nil {
		return fmt.Errorf("failed to merge the encryption key sets: %w", err)
	}
	if k.fileKeySet, err = mergedKeySet(generations, primary, JobFile); err != nil {
		return fmt.Errorf("failed to merge the file key sets: %w", err)
	}
	jwtKeySet, err := mergedKeySet(generations, primary, JobJWT)
	if err != nil {
		return fmt.Errorf("failed to merge the JWT key sets: %w", err)
	}
	if k.aeadEnc, err = aead.New(k.encKeySet); err != nil {
		return fmt.Errorf("failed to create AEAD primitive: %w", err)
	}
	if k.streamEnc, err = streamingaead.New(k.fileKeySet); err != nil {
		return fmt.Errorf("failed to create StreamingAEAD primitive: %w", err)
	}
	if k.primaryStream, err = streamingaead.New(primary.keys[JobFile]); err != nil {
		return fmt.Errorf("failed to create the primary generation's StreamingAEAD primitive: %w", err)
	}
	if k.index, err = mac.New(generations[0].keys[JobIndex]); err != nil {
		return fmt.Errorf("failed to create MAC primitive: %w", err)
	}
	// The replica generation's first, then the others', which a restore tries when the first cannot read the replica
	others := slices.DeleteFunc(slices.Clone(generations), func(g *Generation) bool { return g == replica })
	for _, g := range append([]*Generation{replica}, others...) {
		replicaMAC, err := mac.New(g.keys[JobReplica])
		if err != nil {
			return fmt.Errorf("failed to create MAC primitive: %w", err)
		}
		k.replicaMACs = append(k.replicaMACs, replicaMAC)
	}
	if err := k.createJWTPrimitives(jwtKeySet); err != nil {
		return err
	}
	// A JWT that verified with these generations still does, whichever of them is the primary
	if sameGenerations {
		k.verifiedUserJWTs = old.verifiedUserJWTs
	} else {
		k.verifiedUserJWTs = expirable.NewLRU[[sha256.Size]byte, verifiedUserJWT](verifiedUserJWTsKept, nil, userJWTLifetime)
	}
	config.keys.Store(k)
	return nil
}

// keyPrefix is how a ciphertext made with the encryption key with the Tink ID starts: Tink's start byte and the ID, as
// far as whole base64 characters hold them. It is not a secret: every stored secret shows it.
func keyPrefix(id uint32) string {
	return base64.RawStdEncoding.EncodeToString([]byte{1, byte(id >> 24), byte(id >> 16), byte(id >> 8), byte(id)})[:6]
}

// PrimaryKeyPrefix is how every ciphertext EncryptFor makes starts while the primary generation is the same. A
// ciphertext that starts with anything else is encrypted with another generation's key, or one the server does not
// have.
func (config *SecurityConfig) PrimaryKeyPrefix() string {
	return keyPrefix(config.keys.Load().encKeySet.KeysetInfo().GetPrimaryKeyId())
}

// EncryptionKeyPrefixes are how the ciphertexts made with the generation's encryption key start. KEY_SETS can hold
// more than one key, and has one for each that still decrypts.
func (g *Generation) EncryptionKeyPrefixes() []string {
	prefixes := []string{}
	for _, key := range g.keys[JobEncryption].KeysetInfo().GetKeyInfo() {
		if key.GetStatus() == tinkpb.KeyStatusType_ENABLED {
			prefixes = append(prefixes, keyPrefix(key.GetKeyId()))
		}
	}
	return prefixes
}

// EncryptionKeySet and StreamEncryptionKeySet hold the keys of every generation that encrypt secrets and files, and
// the primary generation's as their primary key
func (config *SecurityConfig) EncryptionKeySet() *keyset.Handle { return config.keys.Load().encKeySet }

func (config *SecurityConfig) StreamEncryptionKeySet() *keyset.Handle {
	return config.keys.Load().fileKeySet
}
