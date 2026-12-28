package db

import (
	"testing"

	"github.com/grahamjenson/nighttroop/modules/workflow"
	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/sql/workflowdb"
)

// A step of a workflow whose version the server no longer has is shown by its states only, and an effect is sent,
// waits for a try, or is not sent again
func TestWorkflowStepsAndEffectsWithNoDefinition(t *testing.T) {
	step := storyStep(nil, &workflowdb.WorkflowRecord{Seq: 3, FromState: "waiting", ToState: "done"})
	require.Equal(t, StoryStep{Seq: 3, Lines: []string{"waiting moved to done"}, To: "done", Moves: []string{"waiting>done"}}, *step)
	require.Equal(t, "sent", storyEffect(&workflowdb.WorkflowEffect{SentAt: new(int64(1))}).Status)
	require.Equal(t, "waiting", storyEffect(&workflowdb.WorkflowEffect{NextAttemptAt: 5}).Status)
	require.Equal(t, "failed", storyEffect(&workflowdb.WorkflowEffect{NextAttemptAt: effectParked}).Status)
}

// A step has each of its moves, for a page to mark them in the picture. A step failed if it ended in the state
// failed, or if it was refused.
func TestAWorkflowStepHasItsMovesAndWhetherItFailed(t *testing.T) {
	definition, err := workflow.Parse([]byte(`
name: light
version: 1
start: start
states:
  start:
    task: start
    next: {done: waiting}
  waiting:
    after: 5m
    then: failed
  failed:
    end: true
`))
	require.NoError(t, err)
	started := storyStep(definition, &workflowdb.WorkflowRecord{Seq: 1, FromState: "", ToState: "waiting",
		RecordJson: `{"version":1,"from":"start","to":"waiting","moves":[{"from":"start","to":"waiting","by":"done"}]}`})
	require.Equal(t, []string{"start>waiting"}, started.Moves)
	require.Equal(t, "waiting", started.To)
	require.False(t, started.Failed)

	failed := storyStep(definition, &workflowdb.WorkflowRecord{Seq: 2, FromState: "waiting", ToState: "failed",
		RecordJson: `{"version":1,"from":"waiting","to":"failed","moves":[{"from":"waiting","to":"failed","by":"after"}]}`})
	require.Equal(t, []string{"waiting>failed"}, failed.Moves)
	require.True(t, failed.Failed)

	refused := storyStep(definition, &workflowdb.WorkflowRecord{Seq: 2, FromState: "waiting", ToState: "waiting",
		RecordJson: `{"version":1,"from":"waiting","to":"waiting","refused":"its context is too large"}`})
	require.True(t, refused.Failed)
	require.Empty(t, refused.Moves)
}
