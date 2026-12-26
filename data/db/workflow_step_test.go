package db_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grahamjenson/nighttroop/modules/workflow"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/testutils"
)

// box waits for an event, or 1 minute, and counts each: an add, a tick of its wait, and how its bell went. grow makes
// its context more than the DB keeps, stop ends it, arm makes its next wait end in a grow, and pause calls the test
// while its step runs.
const boxYAML = `
name: box
version: 1
start: waiting
triggers:
  events: [add]
events:
  add:
    label: Count one
  grow:
    label: Grow the context past what the DB keeps
  stop:
    label: End
  ring:
    label: Send the bell
  arm:
    label: Grow when the next wait ends
  pause:
    label: Call the test while the step runs
  rang:
    label: The bell was sent
  ring_failed:
    label: The bell was not sent
effects:
  bell:
    description: A bell
    tries: 3
    sent: rang
    failed: ring_failed
states:
  waiting:
    on:
      add: add
      grow: grow
      stop: done
      ring: ring
      arm: armed
      pause: pause
      rang: rang
      ring_failed: ring_failed
    after: 1m
    then: tick
  armed:
    after: 1m
    then: grow
  add:
    task: add
    next:
      ok: waiting
  tick:
    question: Does it tick on?
    task: tick
    next:
      ok: waiting
      stop: done
  grow:
    task: grow
    next:
      ok: waiting
  pause:
    task: pause
    next:
      ok: waiting
  ring:
    task: ring
    effects: [bell]
    next:
      ok: waiting
  rang:
    task: rang
    next:
      ok: waiting
  ring_failed:
    task: ring_failed
    next:
      ok: waiting
  done:
    end: true
`

type box struct {
	Adds    int    `json:"adds"`
	Ticks   int    `json:"ticks"`
	Rang    int    `json:"rang"`
	Failed  int    `json:"failed"`
	Why     string `json:"why,omitempty"`     // the payload of the last ring_failed
	Fill    string `json:"fill,omitempty"`    // what grow fills
	Expires int64  `json:"expires,omitempty"` // how many ms a bell can be sent for
}

// boxFixture is a box machine of a version, and what its tests change: how many times grow ran, and what pause calls
type boxFixture struct {
	grows atomic.Int64
	pause func()
}

func (f *boxFixture) machine(t testing.TB, version int) *workflow.Machine[box] {
	ok := workflow.Result{Outcome: "ok"}
	m, err := workflow.Load([]byte(strings.Replace(boxYAML, "version: 1", fmt.Sprintf("version: %d", version), 1)), workflow.Funcs[box]{Tasks: map[string]workflow.Task[box]{
		"add":  func(b *box, _ workflow.Input) (workflow.Result, error) { b.Adds++; return ok, nil },
		"tick": func(b *box, _ workflow.Input) (workflow.Result, error) { b.Ticks++; return ok, nil },
		"rang": func(b *box, _ workflow.Input) (workflow.Result, error) { b.Rang++; return ok, nil },
		"ring_failed": func(b *box, in workflow.Input) (workflow.Result, error) {
			b.Failed, b.Why = b.Failed+1, string(in.Payload)
			return ok, nil
		},
		"grow": func(b *box, _ workflow.Input) (workflow.Result, error) {
			f.grows.Add(1)
			f.pause()
			b.Fill = strings.Repeat("x", 20000)
			return ok, nil
		},
		"pause": func(*box, workflow.Input) (workflow.Result, error) { f.pause(); return ok, nil },
		"ring": func(b *box, _ workflow.Input) (workflow.Result, error) {
			return workflow.Result{Outcome: "ok", Sends: []workflow.Send{{Effect: "bell", Expires: time.Duration(b.Expires) * time.Millisecond}}}, nil
		},
	}})
	require.NoError(t, err)
	return m
}

// boxRunner is a runner of version 1 of the box, whose bell is sent by bell
func boxRunner(t testing.TB, bell db.SendEffect) (*db.WorkflowRunner, *workflowdb.DB, *workflow.Machine[box], *boxFixture) {
	_, controlDB := testutils.NewControlDB(t)
	return boxRunnerOf(t, controlDB.Workflows, bell)
}

func boxRunnerOf(t testing.TB, w *workflowdb.DB, bell db.SendEffect) (*db.WorkflowRunner, *workflowdb.DB, *workflow.Machine[box], *boxFixture) {
	f := &boxFixture{pause: func() {}}
	m := f.machine(t, 1)
	r := db.NewWorkflowRunner(w)
	require.NoError(t, r.Add(db.KindOf(m), map[string]db.SendEffect{"bell": bell}))
	return r, w, m, f
}

func bellSent(context.Context, db.WorkflowEffect) (any, error) { return nil, nil }

func boxOf(t *testing.T, w *workflowdb.DB, id string) box {
	t.Helper()
	var b box
	require.NoError(t, json.Unmarshal([]byte(workflowRow(t, w, id).ContextJson), &b))
	b.Fill = ""
	return b
}

func unreadEvents(t *testing.T, w *workflowdb.DB, id string) int64 {
	t.Helper()
	n, err := w.Queries.CountWorkflowEvents(t.Context(), workflowdb.CountWorkflowEventsParams{WorkflowID: id})
	require.NoError(t, err)
	return n
}

// More workflows than a page that cannot be stepped, as their version is not added to the runner, hide no other: a
// workflow after them all is stepped by its event in the same run, and by its wait when that ends. The run's error
// and its log have one line for them all, not one each.
func TestWorkflowRunnerStepsEachDueWorkflowPastThoseThatFail(t *testing.T) {
	r, w, m, f := boxRunner(t, bellSent)
	ctx := t.Context()
	notAdded := f.machine(t, 2)
	const many = db.MaxWorkflowRun + 10
	for i := range many {
		id, err := db.StartWorkflow(ctx, w, notAdded, db.WorkflowOf{SiteID: fmt.Sprintf("s%d", i)}, box{}, 0)
		require.NoError(t, err)
		require.NoError(t, db.AddWorkflowEvent(ctx, w, id, "add", nil, 1))
	}
	// The good one's event is the newest, and its wait ends the last
	good, err := db.StartWorkflow(ctx, w, m, db.WorkflowOf{SiteID: "good"}, box{}, 5)
	require.NoError(t, err)
	require.NoError(t, db.AddWorkflowEvent(ctx, w, good, "add", nil, 6))

	logs := &bytes.Buffer{}
	testutils.UseLogHandler(t, slog.NewTextHandler(logs, nil))
	err = r.Run(ctx, 5000)
	require.ErrorContains(t, err, fmt.Sprintf("box version 2: it is not added to the runner: %d workflows", many))
	assert.Equal(t, 1, strings.Count(err.Error(), "\n")+1, "one line for the one cause")
	assert.Equal(t, 1, strings.Count(logs.String(), "level=ERROR"), logs.String())
	assert.Contains(t, logs.String(), fmt.Sprintf(`msg="Workflows ran" stepped=%d failed=%d events_dropped=0 effects_expired=0`, many+1, many))
	assert.Equal(t, box{Adds: 1}, boxOf(t, w, good), "its event was read")
	assert.Zero(t, unreadEvents(t, w, good))

	require.Error(t, r.Run(ctx, 10*workflowMinute))
	assert.Equal(t, box{Adds: 1, Ticks: 1}, boxOf(t, w, good), "its wait ended, after the wait of each one that fails")
}

// A workflow whose step failed in a run is not stepped again in it, though the run steps again for each event an
// effect gives
func TestWorkflowRunnerStepsAWorkflowThatFailedOneTimeARun(t *testing.T) {
	r, w, m, f := boxRunner(t, bellSent)
	ctx := t.Context()
	// Its version is not added to the runner, so its step fails and its event stays
	bad, err := db.StartWorkflow(ctx, w, f.machine(t, 2), db.WorkflowOf{SiteID: "bad"}, box{}, 0)
	require.NoError(t, err)
	require.NoError(t, db.AddWorkflowEvent(ctx, w, bad, "add", nil, 1))
	rings, err := db.StartWorkflow(ctx, w, m, db.WorkflowOf{SiteID: "rings"}, box{}, 0)
	require.NoError(t, err)
	require.NoError(t, db.AddWorkflowEvent(ctx, w, rings, "ring", nil, 1))

	// The bell's rang event makes a second round
	logs := &bytes.Buffer{}
	testutils.UseLogHandler(t, slog.NewTextHandler(logs, nil))
	err = r.Run(ctx, 2)
	require.ErrorContains(t, err, "box version 2: it is not added to the runner: 1 workflows, the first "+bad)
	assert.Equal(t, 1, boxOf(t, w, rings).Rang, "the second round read the rang event")
	assert.Equal(t, 1, strings.Count(err.Error(), "\n")+1, "the step that failed ran one time")
	assert.Equal(t, 1, strings.Count(logs.String(), `msg="Workflows ran" stepped=2 failed=1`), logs.String())
	assert.Equal(t, 1, strings.Count(logs.String(), "failed=1"), "the second round did not step it")
	assert.Equal(t, int64(1), unreadEvents(t, w, bad))
}

// An event whose step the DB cannot keep, as its context is more than the column holds, is deleted with its error, so
// the event after it is read, and the workflow's wait still ends
func TestWorkflowEventWhoseStepCannotBeKeptIsDeleted(t *testing.T) {
	r, w, m, _ := boxRunner(t, bellSent)
	ctx := t.Context()
	id, err := db.StartWorkflow(ctx, w, m, db.WorkflowOf{SiteID: "site"}, box{}, 0)
	require.NoError(t, err)
	require.NoError(t, db.AddWorkflowEvent(ctx, w, id, "grow", nil, 1))
	require.NoError(t, db.AddWorkflowEvent(ctx, w, id, "add", nil, 2))

	err = r.Run(ctx, 5000)
	require.ErrorIs(t, err, db.ErrWorkflowStepRefused)
	assert.ErrorContains(t, err, "box version 1: an event was deleted, as its step failed: 1 workflows, the first "+id)
	assert.ErrorContains(t, err, "event grow")
	assert.Equal(t, box{Adds: 1}, boxOf(t, w, id), "the event after it was read")
	assert.Zero(t, unreadEvents(t, w, id))
	require.NoError(t, r.Run(ctx, 10_000), "it is not due again")
	require.NoError(t, r.Run(ctx, 2*workflowMinute))
	assert.Equal(t, box{Adds: 1, Ticks: 1}, boxOf(t, w, id))

	t.Run("RunWorkflow gives the request the event's error", func(t *testing.T) {
		require.NoError(t, db.AddWorkflowEvent(ctx, w, id, "grow", nil, 3*workflowMinute))
		assert.ErrorIs(t, r.RunWorkflow(ctx, id, 3*workflowMinute), db.ErrWorkflowStepRefused)
		assert.Zero(t, unreadEvents(t, w, id))
	})
}

// A wait that ends in a step the DB cannot keep, as its context is more than the column holds, has no event to delete:
// its workflow ends where it is, with a record that says why, so it is not due at each run for ever. The run that ends
// it has the error and logs it one time with its site. The next event of the thing starts a new workflow.
func TestWorkflowWaitWhoseStepCannotBeKeptEndsTheWorkflow(t *testing.T) {
	r, w, m, f := boxRunner(t, bellSent)
	ctx := t.Context()
	of := db.WorkflowOf{SiteID: "bad"}
	bad, err := db.StartWorkflow(ctx, w, m, of, box{}, 0)
	require.NoError(t, err)
	require.NoError(t, db.AddWorkflowEvent(ctx, w, bad, "arm", nil, 1))
	require.NoError(t, r.Run(ctx, 1))
	good, err := db.StartWorkflow(ctx, w, m, db.WorkflowOf{SiteID: "good"}, box{}, 1)
	require.NoError(t, err)

	t.Run("a step that is not kept this time, as its request ended, ends no workflow", func(t *testing.T) {
		stopped, cancel := context.WithCancel(ctx)
		f.pause = cancel
		_, err := db.StepWorkflow(stopped, w, m, bad, workflowMinute+1)
		f.pause = func() {}
		require.ErrorIs(t, err, context.Canceled)
		assert.Nil(t, workflowRow(t, w, bad).EndedAt)
		assert.Equal(t, int64(2), workflowRow(t, w, bad).Seq)
	})
	f.grows.Store(0)

	logs := &bytes.Buffer{}
	testutils.UseLogHandler(t, slog.NewTextHandler(logs, nil))
	const runs = 12 // a minute of the RunWorkflows job
	var failed []error
	for i := range int64(runs) {
		if err := r.Run(ctx, workflowMinute+1+i*5000); err != nil {
			failed = append(failed, err)
		}
	}
	require.Len(t, failed, 1, "only the run that ended it has an error")
	require.ErrorIs(t, failed[0], db.ErrWorkflowStepRefused)
	assert.ErrorContains(t, failed[0], "the first "+bad)
	assert.ErrorContains(t, failed[0], "so the workflow is ended")
	assert.Equal(t, int64(1), f.grows.Load(), "the step that cannot be kept ran one time")
	assert.Equal(t, 1, strings.Count(logs.String(), "level=ERROR"), logs.String())
	assert.Contains(t, logs.String(), "workflow_id="+bad+" site_id=bad")

	row := workflowRow(t, w, bad)
	require.NotNil(t, row.EndedAt)
	assert.Equal(t, workflowMinute+1, *row.EndedAt)
	assert.Equal(t, "armed", row.State, "it ended where it was")
	assert.Equal(t, box{}, boxOf(t, w, bad), "its context is as it was")
	records, err := w.Queries.WorkflowRecords(ctx, workflowdb.WorkflowRecordsParams{WorkflowID: bad, Limit: 1})
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.Equal(t, row.Seq, records[0].Seq)
	var rec workflow.Record
	require.NoError(t, json.Unmarshal([]byte(records[0].RecordJson), &rec))
	lines := m.Definition.Explain(rec)
	require.Len(t, lines, 1)
	assert.Contains(t, lines[0], "1970-01-01 00:01:00: The workflow ended in armed, as its wait ended in a step that cannot be kept: ")
	assert.Contains(t, lines[0], "context_json", "the limit that refused it")

	assert.Equal(t, box{Ticks: 1}, boxOf(t, w, good), "the wait of another workflow ended")
	next, err := db.AddWorkflowEventOrStart(ctx, w, m, of, "add", nil, 2*workflowMinute)
	require.NoError(t, err)
	assert.NotEqual(t, bad, next, "the thing's next event starts a new workflow")
	require.NoError(t, r.Run(ctx, 2*workflowMinute))
	assert.Equal(t, box{Adds: 1}, boxOf(t, w, next))
}

// An event whose step is not kept this time is kept, and the next step reads it: the request that steps it ended, or
// another step moved the workflow first, so the event can move it from where that left it
func TestWorkflowEventWhoseStepIsNotKeptThisTimeIsKept(t *testing.T) {
	_, w, m, f := boxRunner(t, bellSent)
	id, err := db.StartWorkflow(t.Context(), w, m, db.WorkflowOf{SiteID: "site"}, box{}, 0)
	require.NoError(t, err)
	require.NoError(t, db.AddWorkflowEvent(t.Context(), w, id, "pause", nil, 1))
	require.NoError(t, db.AddWorkflowEvent(t.Context(), w, id, "add", nil, 2))

	ctx, cancel := context.WithCancel(t.Context())
	f.pause = cancel
	_, err = db.StepWorkflow(ctx, w, m, id, 5000)
	require.ErrorIs(t, err, context.Canceled)
	assert.NotErrorIs(t, err, db.ErrWorkflowStepRefused)
	assert.Equal(t, int64(2), unreadEvents(t, w, id), "neither event is deleted")

	f.pause = func() { // as a step of another server keeps its step first
		moved, err := w.Queries.StepWorkflow(t.Context(), workflowdb.StepWorkflowParams{ID: id, Was: 1, Seq: 2, State: "waiting", ContextJson: "{}", EnteredAt: 3, UpdatedAt: 3})
		require.NoError(t, err)
		require.Equal(t, int64(1), moved)
	}
	_, err = db.StepWorkflow(t.Context(), w, m, id, 5000)
	require.ErrorIs(t, err, db.ErrWorkflowMoved)
	assert.Equal(t, int64(2), unreadEvents(t, w, id), "neither event is deleted")

	f.pause = func() {}
	moved, err := db.StepWorkflow(t.Context(), w, m, id, 5000)
	require.NoError(t, err)
	assert.Equal(t, 2, moved)
	assert.Equal(t, box{Adds: 1}, boxOf(t, w, id))
}

// The step that ends a workflow deletes the events after the one that ended it, so it is not due again. No query of
// the due workflows gives one that ended, and the next event of the thing starts a new workflow.
func TestWorkflowThatEndsDeletesItsEvents(t *testing.T) {
	r, w, m, _ := boxRunner(t, bellSent)
	ctx, of := t.Context(), db.WorkflowOf{SiteID: "site"}
	id, err := db.StartWorkflow(ctx, w, m, of, box{}, 0)
	require.NoError(t, err)
	for i, event := range []string{"add", "stop", "add", "add"} {
		require.NoError(t, db.AddWorkflowEvent(ctx, w, id, event, nil, int64(i+1)))
	}
	require.NoError(t, r.Run(ctx, 1000))
	row := workflowRow(t, w, id)
	assert.Equal(t, int64(2), *row.EndedAt)
	assert.Equal(t, box{Adds: 1}, boxOf(t, w, id), "the events after the stop were not read")
	assert.Zero(t, unreadEvents(t, w, id))
	assert.Empty(t, due(t, w.Queries, 100*workflowMinute))

	// An event of a workflow that ended, as a server before this one left, is not due
	require.NoError(t, w.Queries.CreateWorkflowEvent(ctx, workflowdb.CreateWorkflowEventParams{WorkflowID: id, Event: "add", OccurredAt: 2000}))
	assert.Empty(t, due(t, w.Queries, 100*workflowMinute))

	next, err := db.AddWorkflowEventOrStart(ctx, w, m, of, "add", nil, 3000)
	require.NoError(t, err)
	assert.NotEqual(t, id, next)
	require.NoError(t, r.Run(ctx, 3000))
	assert.Equal(t, box{Adds: 1}, boxOf(t, w, next))
}

// A workflow that is started for an event the DB refuses is not started
func TestAddWorkflowEventOrStartStartsNoWorkflowWithoutItsEvent(t *testing.T) {
	_, w, m, _ := boxRunner(t, bellSent)
	ctx := t.Context()
	tooLarge := []byte(`"` + strings.Repeat("x", 17000) + `"`)
	id, err := db.AddWorkflowEventOrStart(ctx, w, m, db.WorkflowOf{SiteID: "site"}, "add", tooLarge, 1)
	require.Error(t, err)
	assert.Empty(t, id)
	_, err = w.Queries.GetOpenWorkflow(ctx, workflowdb.GetOpenWorkflowParams{Kind: "box", SiteID: "site"})
	assert.ErrorIs(t, err, sql.ErrNoRows)

	id, err = db.AddWorkflowEventOrStart(ctx, w, m, db.WorkflowOf{SiteID: "site"}, "add", nil, 1)
	require.NoError(t, err)
	assert.Equal(t, int64(1), unreadEvents(t, w, id))
}

// An effect that expires before a try sends it is parked by the next run, which gives its workflow the failed event
// with why, one time. An effect that is parked is not one of the effects to send.
func TestWorkflowRunnerExpiresAnEffectNotSentInTime(t *testing.T) {
	fail := true
	r, w, m, _ := boxRunner(t, func(context.Context, db.WorkflowEffect) (any, error) {
		if fail {
			return nil, errors.New("503")
		}
		return nil, nil
	})
	ctx := t.Context()
	id, err := db.StartWorkflow(ctx, w, m, db.WorkflowOf{SiteID: "site"}, box{Expires: 15_000}, 0)
	require.NoError(t, err)
	require.NoError(t, db.AddWorkflowEvent(ctx, w, id, "ring", nil, 1))
	_ = r.Run(ctx, 1000)   // try 1 fails, and the next is at 11 s
	_ = r.Run(ctx, 11_000) // try 2 fails, and the next is at 71 s, after the bell expires at 15 s
	fail = false

	logs := &bytes.Buffer{}
	testutils.UseLogHandler(t, slog.NewTextHandler(logs, nil))
	require.NoError(t, r.Run(ctx, 50_000))
	assert.Equal(t, box{Expires: 15_000, Failed: 1, Why: `{"error":"expired"}`}, boxOf(t, w, id))
	assert.Contains(t, logs.String(), `msg="Workflows ran" stepped=1 failed=0 events_dropped=0 effects_expired=1`)
	effect, err := w.Queries.GetWorkflowEffect(ctx, workflowdb.GetWorkflowEffectParams{WorkflowID: id, EffectKey: "2.0"})
	require.NoError(t, err)
	assert.Nil(t, effect.SentAt)
	assert.Equal(t, int64(253402300799999), effect.NextAttemptAt, "it is parked")

	require.NoError(t, r.Run(ctx, 55_000))
	assert.Equal(t, 1, boxOf(t, w, id).Failed, "one failed event")
	expired, err := w.Queries.ExpiredWorkflowEffects(ctx, workflowdb.ExpiredWorkflowEffectsParams{Now: 1 << 50, Limit: 10})
	require.NoError(t, err)
	assert.Empty(t, expired)
}

// An effect whose last try fails is given up: it gives its workflow one failed event, with the try's error, and is
// parked, so the run that parks what expired gives no second one
func TestWorkflowRunnerGivesOneFailedEventForAnEffectGivenUp(t *testing.T) {
	r, w, m, _ := boxRunner(t, func(context.Context, db.WorkflowEffect) (any, error) { return nil, errors.New("410 Gone") })
	ctx := t.Context()
	id, err := db.StartWorkflow(ctx, w, m, db.WorkflowOf{SiteID: "site"}, box{}, 0)
	require.NoError(t, err)
	require.NoError(t, db.AddWorkflowEvent(ctx, w, id, "ring", nil, 1))
	for _, at := range []int64{1000, 11_000, 71_000} {
		_ = r.Run(ctx, at) // a try that fails
	}
	require.NoError(t, r.Run(ctx, 80_000))
	require.NoError(t, r.Run(ctx, 90_000))
	b := boxOf(t, w, id)
	assert.Equal(t, 1, b.Failed)
	assert.Equal(t, `{"error":"410 Gone"}`, b.Why)
	effect, err := w.Queries.GetWorkflowEffect(ctx, workflowdb.GetWorkflowEffectParams{WorkflowID: id, EffectKey: "2.0"})
	require.NoError(t, err)
	assert.Equal(t, int64(253402300799999), effect.NextAttemptAt, "it is parked")

	t.Run("one given up before a last try parked it is parked with no second event", func(t *testing.T) {
		key := workflowdb.GetWorkflowEffectParams{WorkflowID: id, EffectKey: "given_up"}
		require.NoError(t, w.Queries.CreateWorkflowEffect(ctx, workflowdb.CreateWorkflowEffectParams{WorkflowID: id, EffectKey: key.EffectKey, Name: "bell", OccurredAt: 1000, ExpiresAt: new(int64(71_000))}))
		for range 3 {
			require.NoError(t, w.Queries.RetryWorkflowEffect(ctx, workflowdb.RetryWorkflowEffectParams{WorkflowID: id, EffectKey: key.EffectKey, NextAttemptAt: 71_000}))
		}
		require.NoError(t, r.Run(ctx, 100_000))
		effect, err := w.Queries.GetWorkflowEffect(ctx, key)
		require.NoError(t, err)
		assert.Equal(t, int64(253402300799999), effect.NextAttemptAt)
		assert.Equal(t, 1, boxOf(t, w, id).Failed)
	})
}

// The trim deletes the effects of a workflow that is still open that are older than the records it keeps
func TestTrimDeletesTheOldEffectsOfAnOpenWorkflow(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	_, w, m, _ := boxRunnerOf(t, controlDB.Workflows, bellSent)
	ctx, q, now := t.Context(), controlDB.Workflows.Queries, time.Now()
	old := now.AddDate(0, 0, -db.TransitionDays-1).UnixMilli()
	id, err := db.StartWorkflow(ctx, w, m, db.WorkflowOf{SiteID: "site"}, box{}, old)
	require.NoError(t, err)
	effects := map[string]int64{"old.sent": old, "old.not_sent": old, "new.sent": now.UnixMilli(), "new.to_send": now.UnixMilli()}
	for key, at := range effects {
		require.NoError(t, q.CreateWorkflowEffect(ctx, workflowdb.CreateWorkflowEffectParams{WorkflowID: id, EffectKey: key, Name: "bell", OccurredAt: at}))
	}
	for _, key := range []string{"old.sent", "new.sent"} {
		require.NoError(t, q.SentWorkflowEffect(ctx, workflowdb.SentWorkflowEffectParams{WorkflowID: id, EffectKey: key, SentAt: now.UnixMilli()}))
	}

	deleted, err := controlDB.TrimWorkflows(ctx, now)
	require.NoError(t, err)
	assert.Equal(t, int64(3), deleted, "the 2 old effects, and the old record of the start")
	for key, at := range effects {
		_, err := q.GetWorkflowEffect(ctx, workflowdb.GetWorkflowEffectParams{WorkflowID: id, EffectKey: key})
		assert.Equal(t, at != old, err == nil, key)
	}
	assert.Nil(t, workflowRow(t, w, id).EndedAt, "the workflow is still open")
}

// The workflows whose wait has ended are read soonest first, and those with an event by their oldest event, a page at
// a time, so a run steps the one that is most late first
func TestDueWorkflowsAreReadInOrderAPageAtATime(t *testing.T) {
	_, w, m, _ := boxRunner(t, bellSent)
	ctx, q := t.Context(), w.Queries
	var ids []string
	for i := range 5 { // the first started has the last wait to end, and two end at the same time
		id, err := db.StartWorkflow(ctx, w, m, db.WorkflowOf{SiteID: fmt.Sprintf("s%d", i)}, box{}, int64(max(4-i, 1))*1000)
		require.NoError(t, err)
		ids = append(ids, id)
	}
	var byWake []string
	for wake, id := int64(0), ""; ; {
		page, err := q.DueWorkflowsByWake(ctx, workflowdb.DueWorkflowsByWakeParams{Now: 10 * workflowMinute, AfterWake: wake, AfterID: id, Limit: 2})
		require.NoError(t, err)
		for _, row := range page {
			byWake, wake, id = append(byWake, row.ID), *row.WakeAt, row.ID
		}
		if len(page) < 2 {
			break
		}
	}
	assert.Equal(t, []string{min(ids[3], ids[4]), max(ids[3], ids[4]), ids[2], ids[1], ids[0]}, byWake)

	for _, i := range []int{2, 0, 2, 4} {
		require.NoError(t, db.AddWorkflowEvent(ctx, w, ids[i], "add", nil, 1))
	}
	var byEvent []string
	for after := int64(0); ; {
		page, err := q.DueWorkflowsByEvent(ctx, workflowdb.DueWorkflowsByEventParams{After: after, Limit: 3})
		require.NoError(t, err)
		for _, row := range page {
			byEvent, after = append(byEvent, row.WorkflowID), row.ID
		}
		if len(page) < 3 {
			break
		}
	}
	assert.Equal(t, []string{ids[2], ids[0], ids[2], ids[4]}, byEvent)
}

// With many workflows that wait, and many effects that are parked, the queries a run makes each time read only what
// is due, by an index: together they take much less than a read of each workflow does. A query plan would show the
// same, but a test runs no SQL of its own.
func TestDueWorkflowQueriesDoNotReadEachRow(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx, w := t.Context(), controlDB.Workflows
	const idle, now = 2000, int64(1_800_000_000_000)
	contextJSON := `{"fill":"` + strings.Repeat("x", 4000) + `"}`
	tx, err := w.SQLiteDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	q := w.Queries.WithTx(tx)
	for i := range idle {
		id, wake := fmt.Sprintf("%024d", i), now+workflowMinute
		require.NoError(t, q.CreateWorkflow(ctx, workflowdb.CreateWorkflowParams{ID: id, Kind: "box", Version: 1, SiteID: "site", IdentityID: int64(i),
			State: "waiting", ContextJson: contextJSON, Seq: 1, EnteredAt: now, WakeAt: &wake, StartedAt: now, UpdatedAt: now}))
		for e := range 5 {
			key := workflowdb.ParkWorkflowEffectParams{WorkflowID: id, EffectKey: fmt.Sprint(e)}
			require.NoError(t, q.CreateWorkflowEffect(ctx, workflowdb.CreateWorkflowEffectParams{WorkflowID: id, EffectKey: key.EffectKey, Name: "bell", OccurredAt: now - 1000, ExpiresAt: new(now - 1)}))
			_, err := q.ParkWorkflowEffect(ctx, key)
			require.NoError(t, err)
		}
	}
	require.NoError(t, tx.Commit())

	const times = 5
	timed := func(read func() int) time.Duration {
		start := time.Now()
		for range times {
			require.Equal(t, read(), read())
		}
		return time.Since(start) / (2 * times)
	}
	each := timed(func() int {
		open, err := w.Queries.OpenWorkflows(ctx, workflowdb.OpenWorkflowsParams{Kind: "box", Limit: idle})
		require.NoError(t, err)
		require.Len(t, open, idle)
		return len(open)
	})
	due := timed(func() int {
		byWake, err := w.Queries.DueWorkflowsByWake(ctx, workflowdb.DueWorkflowsByWakeParams{Now: now, Limit: db.MaxWorkflowRun})
		require.NoError(t, err)
		byEvent, err := w.Queries.DueWorkflowsByEvent(ctx, workflowdb.DueWorkflowsByEventParams{Limit: db.MaxWorkflowRun})
		require.NoError(t, err)
		expired, err := w.Queries.ExpiredWorkflowEffects(ctx, workflowdb.ExpiredWorkflowEffectsParams{Now: now, Limit: db.MaxWorkflowRun})
		require.NoError(t, err)
		effects, err := w.Queries.DueWorkflowEffects(ctx, workflowdb.DueWorkflowEffectsParams{Now: now, Limit: db.MaxWorkflowRun})
		require.NoError(t, err)
		require.Zero(t, len(byWake)+len(byEvent)+len(expired)+len(effects))
		return 0
	})
	t.Logf("%d workflows that wait, %d effects that are parked: a read of each workflow %v, the 4 queries of a run %v", idle, idle*5, each, due)
	assert.Less(t, due, each/10)
}

// Events added by many requests at once, while two runs and the requests' own RunWorkflow step the workflows, are each
// read one time, and each bell is sent one time. The workflow DB is a file, as the server's is, so it has many
// connections. Run it with -race.
func TestWorkflowRunnerReadsEachEventOneTimeWhenManyStepAtOnce(t *testing.T) {
	sqldb, err := workflowdb.OpenSqliteDB(filepath.Join(t.TempDir(), "workflowdb.sqlite"), 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqldb.Close() })
	require.NoError(t, workflowdb.MigrateUp(sqldb))
	queries, err := workflowdb.Prepare(t.Context(), sqldb)
	require.NoError(t, err)
	var sends atomic.Int64
	r, w, m, _ := boxRunnerOf(t, &workflowdb.DB{SQLiteDB: sqldb, Queries: queries}, func(context.Context, db.WorkflowEffect) (any, error) {
		sends.Add(1)
		return nil, nil
	})
	ctx := t.Context()
	const workflows, adders, each = 8, 5, 100
	var ids []string
	for i := range workflows {
		id, err := db.StartWorkflow(ctx, w, m, db.WorkflowOf{SiteID: fmt.Sprintf("s%d", i)}, box{}, 0)
		require.NoError(t, err)
		ids = append(ids, id)
	}
	var runs, adds sync.WaitGroup
	var failed atomic.Int64
	stop := make(chan struct{})
	for range 2 {
		runs.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					_ = r.Run(ctx, 1000)
				}
			}
		})
	}
	for _, id := range ids {
		for adder := range adders {
			adds.Go(func() {
				for i := range each {
					event := "add"
					if adder == 0 && i%5 == 0 {
						event = "ring"
					}
					for {
						err := db.AddWorkflowEvent(ctx, w, id, event, nil, 1)
						if errors.Is(err, db.ErrTooManyWorkflowEvents) {
							time.Sleep(time.Millisecond)
							continue
						} else if err != nil {
							failed.Add(1)
							t.Log(err)
						}
						break
					}
					if i%3 == 0 {
						_ = r.RunWorkflow(ctx, id, 1000)
					}
				}
			})
		}
	}
	adds.Wait()
	close(stop)
	runs.Wait()
	require.NoError(t, r.Run(ctx, 1000))
	require.NoError(t, r.Run(ctx, 1000))
	assert.Zero(t, failed.Load())
	const rings = each / 5
	for _, id := range ids {
		assert.Equal(t, box{Adds: adders*each - rings, Rang: rings}, boxOf(t, w, id), "each add and each rang is counted one time")
		assert.Zero(t, unreadEvents(t, w, id))
	}
	assert.Equal(t, int64(workflows*rings), sends.Load(), "each bell is sent one time")
}
