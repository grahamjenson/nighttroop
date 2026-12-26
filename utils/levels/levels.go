// Package levels is each set of levels of the server, written in one YAML file (levels.yml), by the library
// modules/levels. docs/levels.md draws each one.
package levels

//go:generate go run ./gen/docs

import (
	_ "embed"
	"fmt"
	"maps"
	"slices"

	lib "github.com/grahamjenson/nighttroop/modules/levels"
)

//go:embed levels.yml
var yml []byte

// all is each set of levels of the server, by its name
var all = lib.MustLoad(yml)

// Of is the set of levels with the name. A set that levels.yml does not have is a mistake in the code that asks, so
// it panics, at the start as the caller keeps the set in a var.
func Of(name string) *lib.Set {
	set, ok := all[name]
	if !ok {
		panic(fmt.Sprintf("levels: there is no set %q", name))
	}
	return set
}

// Names are the names of each set of the server, in order
func Names() []string { return slices.Sorted(maps.Keys(all)) }
