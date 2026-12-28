package db

import (
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/sql/workflowdb"
)

// A step of a workflow whose version the server no longer has is shown by its states only, and an effect is sent,
// waits for a try, or is not sent again
func TestWorkflowStepsAndEffectsWithNoDefinition(t *testing.T) {
	require.Equal(t, []string{"waiting moved to done"}, stepLines(nil, &workflowdb.WorkflowRecord{FromState: "waiting", ToState: "done"}))
	require.Equal(t, "sent", storyEffect(&workflowdb.WorkflowEffect{SentAt: new(int64(1))}).Status)
	require.Equal(t, "waiting", storyEffect(&workflowdb.WorkflowEffect{NextAttemptAt: 5}).Status)
	require.Equal(t, "failed", storyEffect(&workflowdb.WorkflowEffect{NextAttemptAt: effectParked}).Status)
}
