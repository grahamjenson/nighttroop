package sitelife_test

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/utils/sitelife"
	"nighttroop.t1d.nz/utils/workflow"
)

// The README's diagram is the YAML's, so it changes with it
func TestTheDiagramIsTheYAML(t *testing.T) {
	m, err := sitelife.Machine()
	require.NoError(t, err)
	readme, err := os.ReadFile("README.md")
	require.NoError(t, err)
	assert.Contains(t, string(readme), "```mermaid\n"+workflow.Mermaid(m.Definition)+"```")
}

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
