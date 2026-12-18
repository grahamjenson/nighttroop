package sitelife_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/utils/sitelife"
	"nighttroop.t1d.nz/utils/workflow"
)

// Each change is made only from the states of the site it is made from, and each workflow ends after its change
func TestChange(t *testing.T) {
	m, err := sitelife.Machine()
	require.NoError(t, err)
	from := map[string][]string{"disable": {"live"}, "enable": {"disabled"}, "archive": {"live", "disabled"},
		"restore": {"archived"}, "unused": {"live", "disabled"}}
	for event, states := range from {
		for _, state := range []string{"live", "disabled", "archived", "deleted"} {
			s, _, err := m.Start(sitelife.Site{State: state}, 0)
			require.NoError(t, err)
			s, _, err = m.Step(s, workflow.Input{At: 1, Event: event, Payload: sitelife.Event("alice")})
			require.NoError(t, err)
			if assert.Contains(t, []string{"done", "archiving", "restoring", "deleting", "refused"}, s.State) && s.State == "refused" {
				assert.NotContains(t, states, state, "%s of a site that is %s", event, state)
			} else {
				assert.Contains(t, states, state, "%s of a site that is %s", event, state)
			}
		}
	}
}
