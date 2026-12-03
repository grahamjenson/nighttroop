// release_snapshot writes each DB's schema, as the migrations make it now, to data/sql/release/<db>.sql. Run it from
// the repository's root at each production release, and commit the files: they are what that release's DBs are, which
// a test migrates with the migrations of every later commit; see docs/migrations.md.
//
//	go run ./cmd/release_snapshot
package main

import (
	"fmt"
	"os"

	"nighttroop.t1d.nz/data/sql/release"
)

func main() {
	if err := release.Write("data/sql/release"); err != nil {
		fmt.Fprintln(os.Stderr, "release_snapshot:", err)
		os.Exit(1)
	}
}
