package controldb_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"

	"nighttroop.t1d.nz/data/sql/controldb"
)

// Each level of a site's storage starts at its part of the limit, and has what the server does from there on
func TestStorageLevelIsFromTheSizeAndTheLimit(t *testing.T) {
	const limit = 1000
	for _, c := range []struct {
		sizeKB int64
		state  string
		traits []string
	}{
		{0, "within", nil},
		{899, "within", nil},
		{900, "near", []string{"near_limit"}},
		{1000, "near", []string{"near_limit"}},
		{1001, "over", []string{"over_limit"}},
		{1500, "over", []string{"over_limit"}},
		{1501, "thinned", []string{"over_limit", "thinned"}},
		{3000, "thinned", []string{"over_limit", "thinned"}},
		{3001, "limited", []string{"over_limit", "thinned", "writes_limited"}},
		{4000, "limited", []string{"over_limit", "thinned", "writes_limited"}},
		{4001, "full", []string{"over_limit", "thinned", "writes_limited", "writes_refused"}},
	} {
		state := controldb.StorageLevel(&c.sizeKB, limit)
		assert.Equal(t, c.state, state, "%d KB of %d", c.sizeKB, limit)
		for _, trait := range []string{"near_limit", "over_limit", "thinned", "writes_limited", "writes_refused"} {
			assert.Equal(t, slices.Contains(c.traits, trait), controldb.StorageLevels.Has(state, trait), "%s of %s", trait, state)
		}
	}
	assert.Equal(t, "within", controldb.StorageLevel(nil, limit), "a size that is not known")
	assert.Equal(t, controldb.StorageLevels.Levels[0].Name, controldb.StorageLevel(nil, limit), "a new site is not measured yet")
	assert.Equal(t, "thinned", controldb.StorageLevelOf(1500.5, limit), "a size that is not a whole number of KB")
	assert.EqualValues(t, 4000, controldb.WritesRefusedFromKB(limit))
}
