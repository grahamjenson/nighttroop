//go:build ignore

package main

import (
	"fmt"
	"log"
	"os"

	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/s3utils"
	"nighttroop.t1d.nz/utils/security"
)

// something like cat a.tar.enc | go run decrypt_tar_lz4_enc.go <its object key>, as host/backup/a.tar.enc, which it was
// encrypted for. It writes each DB in it decompressed, as a.sqlite. A backup kept before at host/backup/a.tar.lz4.enc
// decrypts with that key; without a key, only a backup from before backups were bound decrypts. The keys are KEY_SETS
// and each KEY_SET_<NAME> of the environment: give every one the server has.
func main() {
	// Create Empty Config and
	configs := config.ServerConfig{}
	// Every generation of keys in the environment decrypts: KEY_SETS, and each KEY_SET_<NAME>
	keysetRaw := os.Getenv(consts.KEY_SETS_ENV_KEY)
	generations, err := security.ReadGenerations(keysetRaw, config.NamedKeySets(nil))
	if err != nil {
		log.Fatal(err)
	}
	sc := security.NewSecurityConfig(keysetRaw, consts.Production, "localhost", false)
	if err := sc.UseKeySets(generations, security.KeySets{}); err != nil {
		log.Fatal(err)
	}
	configs.Security = sc

	s3Client := &s3utils.S3Client{ServerConfig: &configs}

	// This takes in stdin and outputs decrypted and decompressed data to folders
	objectKey := ""
	if len(os.Args) > 1 {
		objectKey = os.Args[1]
	}
	if err := s3Client.ExtractTar(os.Stdin, ".", objectKey); err != nil {
		log.Fatal(fmt.Errorf("failed to extract backup: %w", err))
	}
}
