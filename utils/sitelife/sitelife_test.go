package sitelife_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/utils/sitelife"
)

// A site's workflow starts in the state of its row, and a deleted site has none
func TestStarting(t *testing.T) {
	m, err := sitelife.Machine()
	require.NoError(t, err)
	for _, state := range sitelife.States {
		s, _, err := m.Start(sitelife.Site{State: state}, 0)
		require.NoError(t, err)
		assert.Equal(t, state, s.State)
	}
	_, _, err = m.Start(sitelife.Site{State: "deleted"}, 0)
	assert.ErrorContains(t, err, `a site that is "deleted" has no workflow`)
}
