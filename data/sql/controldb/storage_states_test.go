package controldb_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"

	"nighttroop.t1d.nz/data/sql/controldb"
)

// Each state of a site's storage starts at its part of the limit, and has what the server does from there on
func TestStorageStateIsFromTheSizeAndTheLimit(t *testing.T) {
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
		state := controldb.StorageState(&c.sizeKB, limit)
		assert.Equal(t, c.state, state, "%d KB of %d", c.sizeKB, limit)
		for _, trait := range []string{"near_limit", "over_limit", "thinned", "writes_limited", "writes_refused"} {
			assert.Equal(t, slices.Contains(c.traits, trait), controldb.StorageStates.Has(state, trait), "%s of %s", trait, state)
		}
	}
	assert.Equal(t, "within", controldb.StorageState(nil, limit), "a size that is not known")
	assert.Equal(t, controldb.StorageStates.Start, controldb.StorageState(nil, limit), "a new site is not measured yet")
	assert.Equal(t, "thinned", controldb.StorageStateOf(1500.5, limit), "a size that is not a whole number of KB")
}

// A measure moves a site's storage from each state to each other state, as its size changes by any amount
func TestStorageStatesMoveFromEachStateToEachOther(t *testing.T) {
	states := []string{"within", "near", "over", "thinned", "limited", "full"}
	for _, from := range states {
		for _, to := range states {
			if from != to {
				_, err := controldb.StorageStates.Change(from, to)
				assert.NoError(t, err, "%s to %s", from, to)
			}
		}
	}
}
