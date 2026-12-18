package backfilling_test

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/utils/backfilling"
	"nighttroop.t1d.nz/utils/workflow"
)

// The README's diagram is the YAML's, so it changes with it
func TestTheDiagramIsTheYAML(t *testing.T) {
	m, err := backfilling.Machine()
	require.NoError(t, err)
	readme, err := os.ReadFile("README.md")
	require.NoError(t, err)
	assert.Contains(t, string(readme), "```mermaid\n"+workflow.Mermaid(m.Definition)+"```")
}

// A backfill sends its range at once, waits for it, and ends as it went
func TestABackfillSendsItsRangeAndEndsAsItWent(t *testing.T) {
	m, err := backfilling.Machine()
	require.NoError(t, err)
	r := backfilling.Range{From: 1, To: 2, RecentFrom: 3, RecentTo: 4}
	s, rec, err := m.Start(r, 10)
	require.NoError(t, err)
	assert.Equal(t, "backfilling", s.State)
	require.Len(t, rec.Effects, 1)
	assert.Equal(t, "backfill", rec.Effects[0].Name)
	var sent backfilling.Range
	require.NoError(t, json.Unmarshal(rec.Effects[0].Payload, &sent))
	assert.Equal(t, r, sent)

	for event, end := range map[string]string{"backfilled": "done", "backfill_failed": "failed"} {
		next, _, err := m.Step(s, workflow.Input{At: 20, Event: event})
		require.NoError(t, err)
		assert.Equal(t, end, next.State, event)
		assert.True(t, m.Definition.States[next.State].End)
	}
}

// A range with recent days fetches them as well
func TestRanges(t *testing.T) {
	assert.Len(t, backfilling.Range{From: 1, To: 2}.Ranges(), 1)
	assert.Len(t, backfilling.Range{From: 1, To: 2, RecentFrom: 3, RecentTo: 4}.Ranges(), 2)
}
