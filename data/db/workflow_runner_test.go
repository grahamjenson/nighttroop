package db_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grahamjenson/nighttroop/modules/workflow"
	"github.com/grahamjenson/nighttroop/modules/workflow/examples"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/testutils"
)

// connectorRunner is a runner of the connector example, whose fetch is sent by fetch
func connectorRunner(t *testing.T, fetch db.SendEffect) (*db.WorkflowRunner, *workflowdb.DB, *workflow.Machine[examples.Connector]) {
	_, controlDB := testutils.NewControlDB(t)
	m, err := examples.ConnectorMachine()
	require.NoError(t, err)
	r := db.NewWorkflowRunner(controlDB.Workflows)
	require.NoError(t, r.Add(db.KindOf(m), map[string]db.SendEffect{"fetch": fetch}))
	return r, controlDB.Workflows, m
}

func workflowRow(t *testing.T, w *workflowdb.DB, id string) *workflowdb.Workflow {
	row, err := w.Queries.GetWorkflow(t.Context(), workflowdb.GetWorkflowParams{ID: id})
	require.NoError(t, err)
	return row
}

// A run sends the fetch that the connector asked for, gives the connector the synced event with what the fetch sent,
// and steps it by that event in the same run. When its wait ends, the next run fetches again.
func TestWorkflowRunnerSendsEffectsAndGivesEvents(t *testing.T) {
	var sent []db.WorkflowEffect
	r, w, m := connectorRunner(t, func(_ context.Context, e db.WorkflowEffect) (any, error) {
		sent = append(sent, e)
		return map[string]int{"records": 288}, nil
	})
	id, err := db.StartWorkflow(t.Context(), w, m, db.WorkflowOf{SiteID: "site", Subject: "dexcom"}, examples.Connector{}, 0)
	require.NoError(t, err)

	require.NoError(t, r.Run(t.Context(), 0))
	require.Len(t, sent, 1)
	assert.Equal(t, db.WorkflowEffect{WorkflowID: id, Of: db.WorkflowOf{SiteID: "site", Subject: "dexcom"}, Name: "fetch", Key: "1.0",
		Payload: sent[0].Payload, Try: 1}, sent[0])
	row := workflowRow(t, w, id)
	assert.Equal(t, "waiting", row.State, "the synced event moved it in the same run")
	assert.JSONEq(t, `{"synced": true, "failures": 0, "backoff": 0, "last_error": "", "records": 288}`, row.ContextJson)

	effect, err := w.Queries.GetWorkflowEffect(t.Context(), workflowdb.GetWorkflowEffectParams{WorkflowID: id, EffectKey: "1.0"})
	require.NoError(t, err)
	assert.Equal(t, int64(0), *effect.SentAt)
	assert.JSONEq(t, `{"records": 288}`, *effect.ResultJson)

	require.NoError(t, r.Run(t.Context(), 30_000))
	assert.Len(t, sent, 1, "the sent fetch is not sent again, and the wait has not ended")
	require.NoError(t, r.Run(t.Context(), 60_000))
	assert.Len(t, sent, 2, "the wait ended, so it fetched again")
	assert.Equal(t, "waiting", workflowRow(t, w, id).State)
}

// A fetch that fails is tried again after each of EffectWaits. Its last try gives the connector the sync_failed event
// with why, and a connector that never synced is disabled.
func TestWorkflowRunnerTriesAnEffectAgainThenFails(t *testing.T) {
	tries := 0
	r, w, m := connectorRunner(t, func(context.Context, db.WorkflowEffect) (any, error) {
		tries++
		return nil, errors.New("401 Unauthorized")
	})
	id, err := db.StartWorkflow(t.Context(), w, m, db.WorkflowOf{SiteID: "site", Subject: "dexcom"}, examples.Connector{}, 0)
	require.NoError(t, err)

	require.NoError(t, r.Run(t.Context(), 0), "a try that failed is logged, and is not the run's error")
	assert.Equal(t, "fetching", workflowRow(t, w, id).State)
	require.NoError(t, r.Run(t.Context(), 9_000), "the next try waits 10s")
	assert.Equal(t, 1, tries)
	require.NoError(t, r.Run(t.Context(), 10_000))
	assert.Equal(t, 2, tries)
	require.NoError(t, r.Run(t.Context(), 70_000))
	assert.Equal(t, 3, tries)

	row := workflowRow(t, w, id)
	assert.Equal(t, "disabled", row.State)
	assert.Contains(t, row.ContextJson, `"last_error":"401 Unauthorized"`)
	effect, err := w.Queries.GetWorkflowEffect(t.Context(), workflowdb.GetWorkflowEffectParams{WorkflowID: id, EffectKey: "1.0"})
	require.NoError(t, err)
	assert.Nil(t, effect.SentAt)
	assert.Equal(t, int64(70_000), *effect.ExpiresAt, "it is never sent")
	assert.Equal(t, int64(3), effect.Attempts)
	require.NoError(t, r.Run(t.Context(), 200_000))
	assert.Equal(t, 3, tries)
}

// ping waits for the pong its ping effect gives, or a stop, which ends it
const ping = `
name: ping
version: 1
start: ping
events:
  pong:
    label: The ping was sent
  stop:
    label: Stop pinging
effects:
  ping:
    description: A ping
    sent: pong
states:
  ping:
    task: ping
    effects: [ping]
    next:
      pinged: waiting
  waiting:
    on:
      pong: done
      stop: done
    after: 24h
    then: done
  done:
    end: true
`

type pinged struct{}

func pingMachine(t *testing.T) *workflow.Machine[pinged] {
	m, err := workflow.Load([]byte(ping), workflow.Funcs[pinged]{Tasks: map[string]workflow.Task[pinged]{
		"ping": func(*pinged, workflow.Input) (workflow.Result, error) {
			return workflow.Result{Outcome: "pinged", Sends: []workflow.Send{{Effect: "ping"}}}, nil
		},
	}})
	require.NoError(t, err)
	return m
}

func pingRunner(t *testing.T, send db.SendEffect) (*db.WorkflowRunner, *workflowdb.DB, *workflow.Machine[pinged]) {
	_, controlDB := testutils.NewControlDB(t)
	m := pingMachine(t)
	r := db.NewWorkflowRunner(controlDB.Workflows)
	require.NoError(t, r.Add(db.KindOf(m), map[string]db.SendEffect{"ping": send}))
	return r, controlDB.Workflows, m
}

// An effect of a workflow that ended is still sent, one time, and its event is dropped
func TestWorkflowRunnerSendsTheEffectsOfAnEndedWorkflow(t *testing.T) {
	pings := 0
	r, w, m := pingRunner(t, func(context.Context, db.WorkflowEffect) (any, error) { pings++; return nil, nil })
	ctx := t.Context()
	id, err := db.StartWorkflow(ctx, w, m, db.WorkflowOf{SiteID: "site"}, pinged{}, 0)
	require.NoError(t, err)
	require.NoError(t, db.AddWorkflowEvent(ctx, w, id, "stop", nil, 0))
	_, err = db.StepWorkflow(ctx, w, m, id, 0)
	require.NoError(t, err)
	require.NotNil(t, workflowRow(t, w, id).EndedAt)

	require.NoError(t, r.Run(ctx, 1000))
	require.NoError(t, r.Run(ctx, 2000))
	assert.Equal(t, 1, pings)
	events, err := w.Queries.CountWorkflowEvents(ctx, workflowdb.CountWorkflowEventsParams{WorkflowID: id})
	require.NoError(t, err)
	assert.Zero(t, events)
}

// RunWorkflow steps one workflow, sends its effects and steps it by their events, so a request sees where it ended
func TestRunWorkflow(t *testing.T) {
	r, w, m := pingRunner(t, func(context.Context, db.WorkflowEffect) (any, error) { return nil, nil })
	id, err := db.StartWorkflow(t.Context(), w, m, db.WorkflowOf{SiteID: "site"}, pinged{}, 0)
	require.NoError(t, err)
	require.NoError(t, r.RunWorkflow(t.Context(), id, 0))
	assert.Equal(t, "done", workflowRow(t, w, id).State)

	t.Run("it is the error of an effect that fails", func(t *testing.T) {
		r, w, m := pingRunner(t, func(context.Context, db.WorkflowEffect) (any, error) { return nil, errors.New("no network") })
		id, err := db.StartWorkflow(t.Context(), w, m, db.WorkflowOf{SiteID: "site"}, pinged{}, 0)
		require.NoError(t, err)
		assert.ErrorContains(t, r.RunWorkflow(t.Context(), id, 0), "no network")
		assert.Equal(t, "waiting", workflowRow(t, w, id).State)
	})
}

// A run that read an effect while another sent it does not send it again
func TestWorkflowRunnerSendsAnEffectOneTime(t *testing.T) {
	var pings atomic.Int32
	inside, release := make(chan struct{}), make(chan struct{})
	r, w, m := pingRunner(t, func(context.Context, db.WorkflowEffect) (any, error) {
		if pings.Add(1) == 1 {
			close(inside)
			<-release
		}
		return nil, nil
	})
	_, err := db.StartWorkflow(t.Context(), w, m, db.WorkflowOf{SiteID: "site"}, pinged{}, 0)
	require.NoError(t, err)

	var wg sync.WaitGroup
	wg.Go(func() { assert.NoError(t, r.Run(t.Context(), 0)) })
	<-inside
	wg.Go(func() { assert.NoError(t, r.Run(t.Context(), 0)) })
	time.Sleep(100 * time.Millisecond) // the second run reads the effect, and waits for the first to send it
	close(release)
	wg.Wait()
	assert.Equal(t, int32(1), pings.Load())
}

// A runner steps a workflow only by the machine of its kind and version, and needs a sender of each effect
func TestWorkflowRunnerKinds(t *testing.T) {
	r, w, _ := pingRunner(t, func(context.Context, db.WorkflowEffect) (any, error) { return nil, nil })
	connector, err := examples.ConnectorMachine()
	require.NoError(t, err)
	id, err := db.StartWorkflow(t.Context(), w, connector, db.WorkflowOf{SiteID: "site"}, examples.Connector{}, 0)
	require.NoError(t, err)
	assert.ErrorContains(t, r.RunWorkflow(t.Context(), id, 0), "workflow "+id+" is connector version 1, which is not added to the runner")

	pings, err := workflow.Load([]byte(ping), workflow.Funcs[pinged]{Tasks: map[string]workflow.Task[pinged]{
		"ping": func(*pinged, workflow.Input) (workflow.Result, error) { return workflow.Result{}, nil }}})
	require.NoError(t, err)
	send := func(context.Context, db.WorkflowEffect) (any, error) { return nil, nil }
	assert.ErrorContains(t, r.Add(db.KindOf(pings), map[string]db.SendEffect{"ping": send}), "ping version 1 is added")
	r = db.NewWorkflowRunner(w)
	assert.ErrorContains(t, r.Add(db.KindOf(pings), nil), "effect ping has no sender")
	assert.ErrorContains(t, r.Add(db.KindOf(pings), map[string]db.SendEffect{"ping": send, "pong": send}), "pong is not one of its effects")
}

// OnMoved is told of each step that moved a workflow, after it is kept, by a run and by RunWorkflow, with what the
// workflow is of and the step's moves. A step that did not move it, and the workflow's start, are not told.
func TestWorkflowRunnerTellsOnMovedOfEachStepThatMoved(t *testing.T) {
	r, w, m := connectorRunner(t, func(context.Context, db.WorkflowEffect) (any, error) { return map[string]int{"records": 1}, nil })
	type told struct {
		id    string
		of    db.WorkflowOf
		moves []workflow.Move
		event string
	}
	var steps []told
	r.OnMoved(db.KindOf(m), func(_ context.Context, moved db.WorkflowMoved) {
		id, of, moves := moved.ID, moved.Of, moved.Record.Moves
		assert.JSONEq(t, workflowRow(t, w, id).ContextJson, string(moved.Context), "it is told the context after the step")
		assert.Equal(t, moves[len(moves)-1].To, workflowRow(t, w, id).State, "the step is kept before it is told")
		steps = append(steps, told{id, of, moves, moved.Record.Input.Event})
	})
	of := db.WorkflowOf{SiteID: "site", Subject: "dexcom"}
	id, err := db.StartWorkflow(t.Context(), w, m, of, examples.Connector{}, 0)
	require.NoError(t, err)
	assert.Empty(t, steps, "the start is not a step of the runner")

	require.NoError(t, r.Run(t.Context(), 0))
	require.Len(t, steps, 1, "the synced event moved it")
	assert.Equal(t, id, steps[0].id)
	assert.Equal(t, of, steps[0].of)
	require.NotEmpty(t, steps[0].moves)
	assert.Equal(t, "synced", steps[0].moves[0].By)
	assert.Equal(t, "synced", steps[0].event, "it is told the step's input")

	require.NoError(t, r.Run(t.Context(), 30_000))
	assert.Len(t, steps, 1, "a run that moved nothing tells nothing")
	require.NoError(t, r.RunWorkflow(t.Context(), id, 60_000))
	assert.Len(t, steps, 3, "the wait ended, then the synced event moved it")
}
