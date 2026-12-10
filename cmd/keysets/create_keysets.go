//go:build ignore

package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/tink-crypto/tink-go/v2/aead"
	"github.com/tink-crypto/tink-go/v2/insecurecleartextkeyset"
	"github.com/tink-crypto/tink-go/v2/jwt"
	"github.com/tink-crypto/tink-go/v2/keyset"
	"github.com/tink-crypto/tink-go/v2/mac"
	tinkpb "github.com/tink-crypto/tink-go/v2/proto/tink_go_proto"
	"github.com/tink-crypto/tink-go/v2/streamingaead"

	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/security"
)

// create_keysets prints new keys. See docs/deploy/roll_keys.md.
//
//	go run cmd/keysets/create_keysets.go         the value of KEY_SETS, for a new server
//	go run cmd/keysets/create_keysets.go 2027A   the line KEY_SET_2027A=<value>, a new generation of keys for a
//	                                             server that has KEY_SETS, to roll its keys
func main() {
	if len(os.Args) > 1 {
		newGeneration(os.Args[1])
		return
	}
	// KEY_SETS is four key sets, in the order security.ReadGenerations reads them: encryption, file, JWT, MAC
	keySets := []string{}
	for _, template := range []*tinkpb.KeyTemplate{aead.AES256GCMKeyTemplate(), streamingaead.AES256GCMHKDF4KBKeyTemplate(),
		jwt.HS256Template(), mac.HMACSHA256Tag256KeyTemplate()} {
		handle, err := keyset.NewHandle(template)
		if err != nil {
			log.Fatal(fmt.Errorf("failed to create a keyset: %w", err))
		}
		written := new(bytes.Buffer)
		if err := insecurecleartextkeyset.Write(handle, keyset.NewBinaryWriter(written)); err != nil {
			log.Fatal(fmt.Errorf("failed to create a keyset: %w", err))
		}
		keySets = append(keySets, base64.RawStdEncoding.EncodeToString(written.Bytes()))
	}
	if _, err := fmt.Print(strings.Join(keySets, ",")); err != nil {
		log.Fatal(fmt.Errorf("failed to write keysets: %w", err))
	}
}

// newGeneration prints the line that sets the generation with name, and on stderr what to do with it. It changes and
// checks nothing of the server's keys. If they are in the environment, it makes sure that the new keys' Tink key IDs
// are not theirs.
func newGeneration(name string) {
	generation, err := security.NewGeneration(name)
	if err != nil {
		log.Fatal(err)
	}
	value, err := generation.Encode()
	if err != nil {
		log.Fatal(err)
	}
	keySets, named := os.Getenv(consts.KEY_SETS_ENV_KEY), config.NamedKeySets(nil)
	if _, set := named[name]; set {
		log.Fatal(fmt.Errorf("%s is set already: give the new generation another name", generation.EnvVar()))
	}
	if _, err := security.ReadGenerations(keySets, named); err == nil {
		named[name] = value
		if _, err := security.ReadGenerations(keySets, named); err != nil {
			log.Fatal(fmt.Errorf("run this again: %w", err))
		}
	}
	fmt.Printf("%s=%s\n", generation.EnvVar(), value)
	fmt.Fprintf(os.Stderr, `
1. Save the line above in the password manager as a new entry. Change no other entry.
   If it is lost, the backups and secrets that this generation encrypts cannot be read.
2. Give it to the server: fly secrets set --app <app> %s=<value>
The server reads it at its next start. It changes nothing until a control admin promotes it.
`, generation.EnvVar())
}
