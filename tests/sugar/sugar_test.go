// Package sugar_test runs the sugartest scripts (.sugar) of this folder: each puts data into a new site and checks the
// alarms and the values the server makes of it. See tests/dsl/sugartest for the steps of a script.
package sugar_test

import (
	"embed"
	"io/fs"
	"path/filepath"
	"testing"

	"nighttroop.t1d.nz/tests/dsl/sugartest"
)

//go:embed */*.sugar
var scripts embed.FS

// TestSugarScripts runs each .sugar file, each on its own site
func TestSugarScripts(t *testing.T) {
	count := 0
	err := fs.WalkDir(scripts, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".sugar" {
			return err
		}
		count++
		t.Run(path, func(t *testing.T) {
			sugartest.RunFile(t, scripts, path)
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if count == 0 {
		t.Fatal("no .sugar scripts")
	}
}
