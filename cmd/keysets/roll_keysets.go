//go:build ignore

package main

import (
	"flag"
	"fmt"
	"log"
	"os"

	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/security"
)

// roll_keysets prints the KEY_SETS of the environment with a new primary key in its encryption, file and JWT key
// sets, which keep their older keys to decrypt and verify with. With -drop-old it prints KEY_SETS without the older
// encryption and JWT keys. See docs/deploy/roll_keys.md.
//
//	KEY_SETS=... go run cmd/keysets/roll_keysets.go [-drop-old]
func main() {
	dropOld := flag.Bool("drop-old", false, "remove the encryption and JWT keys that are not primary")
	flag.Parse()
	change := security.RollKeySets
	if *dropOld {
		change = security.DropOldKeySets
	}
	keySets, err := change(os.Getenv(consts.KEY_SETS_ENV_KEY))
	if err != nil {
		log.Fatal(fmt.Errorf("KEY_SETS cannot be changed: %w", err))
	}
	fmt.Print(keySets)
}
