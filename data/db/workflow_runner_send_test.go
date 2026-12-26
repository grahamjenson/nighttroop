package db_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

// bell rings a bell at each ring event, and counts each bell that rang and each that failed. Its bell has 3 tries.
const bell = `
name: bell
version: 1
start: waiting
events:
  ring:
    label: Ring the bell
  rang:
    label: The bell rang
  ring_failed:
    label: The bell did not ring
  stop:
    label: The bell is taken down
effects:
  bell:
    description: A bell
    tries: 3
    sent: rang
    failed: ring_failed
states:
  waiting:
    on:
      ring: ring
      rang: rang
      ring_failed: failed
      stop: stopped
    after: 24h
    then: stopped
  ring:
    task: ring
    effects: [bell]
    next:
      ok: waiting
  rang:
    task: rang
    next:
      ok: waiting
  failed:
    task: failed
    next:
      ok: waiting
  stopped:
    end: true
`

// belfry is the context of a bell workflow: how many bells rang and failed, the last one's payload if it is small (a
// context cannot hold all that an event can), and how long a bell can be sent for, in milliseconds, 0 for ever
type belfry struct {
	Rang    int             `json:"rang"`
	Failed  int             `json:"failed"`
	Last    json.RawMessage `json:"last,omitempty"`
	Expires int64           `json:"expires,omitempty"`
}

func bellMachine(t testing.TB) *workflow.Machine[belfry] {
	m, err := workflow.Load([]byte(bell), workflow.Funcs[belfry]{Tasks: map[string]workflow.Task[belfry]{
		"ring": func(b *belfry, _ workflow.Input) (workflow.Result, error) {
			return workflow.Result{Outcome: "ok", Sends: []workflow.Send{{Effect: "bell", Expires: time.Duration(b.Expires) * time.Millisecond}}}, nil
		},
		"rang": func(b *belfry, in workflow.Input) (workflow.Result, error) {
			b.Rang, b.Last = b.Rang+1, nil
			if len(in.Payload) <= 1024 {
				b.Last = in.Payload
			}
			return workflow.Result{Outcome: "ok"}, nil
		},
		"failed": func(b *belfry, in workflow.Input) (workflow.Result, error) {
			b.Failed, b.Last = b.Failed+1, in.Payload
			return workflow.Result{Outcome: "ok"}, nil
		},
	}})
	require.NoError(t, err)
	return m
}

// bellRunner is a runner of the bell workflow, whose bell is sent by send
func bellRunner(t testing.TB, send db.SendEffect) (*db.WorkflowRunner, *workflowdb.DB, *workflow.Machine[belfry]) {
	_, controlDB := testutils.NewControlDB(t)
	return bellRunnerOf(t, controlDB.Workflows, send)
}

func bellRunnerOf(t testing.TB, w *workflowdb.DB, send db.SendEffect) (*db.WorkflowRunner, *workflowdb.DB, *workflow.Machine[belfry]) {
	m := bellMachine(t)
	r := db.NewWorkflowRunner(w)
	require.NoError(t, r.Add(db.KindOf(m), map[string]db.SendEffect{"bell": send}))
	return r, w, m
}

// workflowFileDB is a workflow DB in a file, with many connections, as the server's is: a test's is in memory, with one
func workflowFileDB(t testing.TB) *workflowdb.DB {
	sqldb, err := workflowdb.OpenSqliteDB(filepath.Join(t.TempDir(), "workflows.sqlite"), 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqldb.Close() })
	require.NoError(t, workflowdb.MigrateUp(sqldb))
	q, err := workflowdb.Prepare(t.Context(), sqldb)
	require.NoError(t, err)
	return &workflowdb.DB{SQLiteDB: sqldb, Queries: q}
}

// ringing starts a bell workflow of a site with a bell to send: its ring event is stepped at at
func ringing(t testing.TB, w *workflowdb.DB, m *workflow.Machine[belfry], site string, b belfry, at int64) string {
	id, err := db.StartWorkflow(t.Context(), w, m, db.WorkflowOf{SiteID: site}, b, at)
	require.NoError(t, err)
	require.NoError(t, db.AddWorkflowEvent(t.Context(), w, id, "ring", nil, at))
	_, err = db.StepWorkflow(t.Context(), w, m, id, at)
	require.NoError(t, err)
	return id
}

func bellOf(t testing.TB, w *workflowdb.DB, id string) *workflowdb.WorkflowEffect {
	effect, err := w.Queries.GetWorkflowEffect(t.Context(), workflowdb.GetWorkflowEffectParams{WorkflowID: id, EffectKey: "2.0"})
	require.NoError(t, err)
	return effect
}

func belfryOf(t *testing.T, w *workflowdb.DB, id string) belfry {
	var b belfry
	require.NoError(t, json.Unmarshal([]byte(workflowRow(t, w, id).ContextJson), &b))
	return b
}

func realClock() int64 { return time.Now().UnixMilli() }

// A sender that does not answer delays no other workflow's effect: the run sends the workflows' effects at one time
func TestWorkflowRunnerSlowSenderDelaysNoOtherWorkflow(t *testing.T) {
	const slow = time.Second
	var start time.Time
	var urgentAfter atomic.Int64
	r, w, m := bellRunner(t, func(ctx context.Context, e db.WorkflowEffect) (any, error) {
		if e.Of.SiteID == "urgent" {
			urgentAfter.Store(int64(time.Since(start)))
			return nil, nil
		}
		time.Sleep(slow)
		return nil, errors.New("the push service did not answer")
	})
	for _, site := range []string{"slow1", "slow2", "slow3", "urgent"} {
		ringing(t, w, m, site, belfry{}, 0)
	}
	start = time.Now()
	require.NoError(t, r.Run(t.Context(), 0))
	assert.Less(t, time.Duration(urgentAfter.Load()), slow/2, "it did not wait for a slow one")
	assert.Less(t, time.Since(start), 2*slow, "the slow ones were sent at one time")
}

// One workflow's effects are sent one at a time, in the order of their steps, though the workflows are sent at one time
func TestWorkflowRunnerSendsAWorkflowsEffectsInOrder(t *testing.T) {
	var mu sync.Mutex
	sent, sending := map[string][]string{}, map[string]bool{}
	r, w, m := bellRunner(t, func(_ context.Context, e db.WorkflowEffect) (any, error) {
		mu.Lock()
		assert.False(t, sending[e.WorkflowID], "two effects of one workflow at one time")
		sending[e.WorkflowID] = true
		mu.Unlock()
		time.Sleep(5 * time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		sending[e.WorkflowID] = false
		sent[e.WorkflowID] = append(sent[e.WorkflowID], e.Key)
		return nil, nil
	})
	var ids []string
	for i := range 5 {
		id := ringing(t, w, m, fmt.Sprintf("site%d", i), belfry{}, 0)
		for at := range 2 {
			require.NoError(t, db.AddWorkflowEvent(t.Context(), w, id, "ring", nil, int64(at+1)))
		}
		_, err := db.StepWorkflow(t.Context(), w, m, id, 2)
		require.NoError(t, err)
		ids = append(ids, id)
	}
	require.NoError(t, r.Run(t.Context(), 10))
	for _, id := range ids {
		assert.Equal(t, []string{"2.0", "3.0", "4.0"}, sent[id])
	}
}

// The runner reads its clock at each send: an effect that expired while the run sent others is not sent, an effect is
// kept as sent at the time it was sent, and a try that failed waits from when it failed
func TestWorkflowRunnerReadsTheClockAtEachSend(t *testing.T) {
	const slow = 600 * time.Millisecond
	var sentAt atomic.Int64
	r, w, m := bellRunner(t, func(_ context.Context, e db.WorkflowEffect) (any, error) {
		if e.Of.SiteID == "slow" {
			time.Sleep(slow)
			return nil, errors.New("the push service did not answer")
		}
		time.Sleep(slow / 2)
		sentAt.Store(realClock())
		return nil, nil
	})
	r.Clock = realClock
	now := realClock()
	sent := ringing(t, w, m, "sent", belfry{}, now)
	// A workflow whose first bell takes the time in which its next bell expires
	expired := ringing(t, w, m, "slow", belfry{}, now)
	require.NoError(t, w.Queries.CreateWorkflowEffect(t.Context(), workflowdb.CreateWorkflowEffectParams{WorkflowID: expired, EffectKey: "9.0",
		Name: "bell", OccurredAt: now, ExpiresAt: new(now + slow.Milliseconds()/2)}))

	require.NoError(t, r.Run(t.Context(), now))
	ended := realClock()

	second, err := w.Queries.GetWorkflowEffect(t.Context(), workflowdb.GetWorkflowEffectParams{WorkflowID: expired, EffectKey: "9.0"})
	require.NoError(t, err)
	assert.Nil(t, second.SentAt, "it expired while its workflow's first bell was sent, so it is not sent")
	assert.Zero(t, second.Attempts)
	assert.InDelta(t, sentAt.Load(), *bellOf(t, w, sent).SentAt, 100, "sent_at is when it was sent, not when the run started")
	assert.InDelta(t, ended+db.EffectWaits[0].Milliseconds(), bellOf(t, w, expired).NextAttemptAt, 300, "the wait is from the try's end")
}

// A request's RunWorkflow does not wait for another workflow's send that does not answer
func TestRunWorkflowWaitsForNoOtherWorkflowsSend(t *testing.T) {
	hung, release := make(chan struct{}), make(chan struct{})
	r, w, m := bellRunner(t, func(_ context.Context, e db.WorkflowEffect) (any, error) {
		if e.Of.SiteID == "slow" {
			close(hung)
			<-release
		}
		return nil, nil
	})
	slow := ringing(t, w, m, "slow", belfry{}, 0)
	var ids []string
	for i := range 500 { // with a lock for each of 64 groups of workflows, some of these waited
		ids = append(ids, ringing(t, w, m, fmt.Sprintf("s%d", i), belfry{}, 0))
	}
	var wg sync.WaitGroup
	wg.Go(func() { assert.NoError(t, r.RunWorkflow(t.Context(), slow, 0)) })
	<-hung
	done := make(chan struct{})
	go func() {
		for _, id := range ids {
			assert.NoError(t, r.RunWorkflow(t.Context(), id, 0))
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Error("a RunWorkflow waited for the send of another workflow")
	}
	close(release)
	wg.Wait()
	<-done
	assert.Equal(t, 1, belfryOf(t, w, slow).Rang)
}

// A run sends the effects that expire soonest first, as an urgent push expires soonest, and still sends the oldest
// effect with no expiry in the same run, though more effects expire than a run reads
func TestWorkflowRunnerSendsUrgentEffectsFirstAndStarvesNone(t *testing.T) {
	var mu sync.Mutex
	var order []string
	r, w, m := bellRunner(t, func(_ context.Context, e db.WorkflowEffect) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		order = append(order, e.Of.SiteID)
		if e.Of.SiteID != "old" && e.Of.SiteID != "urgent" {
			return nil, errors.New("503") // it waits for its next try, so the run reads the effects one time
		}
		return nil, nil
	})
	ringing(t, w, m, "old", belfry{}, 0)
	for i := range db.MaxWorkflowRun + 10 {
		ringing(t, w, m, fmt.Sprintf("s%d", i), belfry{Expires: 600_000}, 1)
	}
	ringing(t, w, m, "urgent", belfry{Expires: 30_000}, 2)

	effects, err := w.Queries.UrgentWorkflowEffects(t.Context(), workflowdb.UrgentWorkflowEffectsParams{Now: 10, Limit: 3})
	require.NoError(t, err)
	assert.Equal(t, int64(30_002), *effects[0].ExpiresAt, "the effect that expires soonest is read first")

	require.NoError(t, r.Run(t.Context(), 10))
	require.Contains(t, order, "old", "the oldest effect is sent in the run, though it never expires")
	position := func(site string) int {
		for i, s := range order {
			if s == site {
				return i
			}
		}
		return -1
	}
	assert.Less(t, position("urgent"), 3*db.MaxSending, "the urgent effect is one of the first sent")
}

// A sender says what the runner does with an effect that was not sent: an EffectError that is Permanent fails it now,
// one with After waits that long, and any other error is tried again after the next of EffectWaits. None is the
// run's error.
func TestWorkflowRunnerEffectErrors(t *testing.T) {
	gone := errors.New("410 the device's token is gone")
	for _, c := range []struct {
		name               string
		err                error
		tries, failed      int
		nextTry, expiresAt int64
	}{
		{name: "a permanent error fails the effect at its first try", err: &db.EffectError{Err: gone, Permanent: true}, tries: 1, failed: 1, expiresAt: 1000},
		{name: "a wrapped permanent error does too", err: fmt.Errorf("push: %w", &db.EffectError{Err: gone, Permanent: true}), tries: 1, failed: 1, expiresAt: 1000},
		{name: "an error with a wait is tried after it", err: &db.EffectError{Err: errors.New("429"), After: 45 * time.Second}, tries: 1, nextTry: 46_000},
		{name: "a wait shorter than the runner's is the runner's", err: &db.EffectError{Err: errors.New("429"), After: time.Second}, tries: 2, nextTry: 71_000},
		{name: "a wait is at most the longest of the runner's", err: &db.EffectError{Err: errors.New("429"), After: 48 * time.Hour}, tries: 1, nextTry: 3_601_000},
		{name: "any other error is tried again", err: errors.New("503"), tries: 2, nextTry: 71_000},
	} {
		t.Run(c.name, func(t *testing.T) {
			tries := 0
			r, w, m := bellRunner(t, func(context.Context, db.WorkflowEffect) (any, error) { tries++; return nil, c.err })
			id := ringing(t, w, m, "site", belfry{}, 0)
			require.NoError(t, r.Run(t.Context(), 1000), "an effect that was not sent is not the run's error")
			require.NoError(t, r.Run(t.Context(), 11_000))
			assert.Equal(t, c.tries, tries)
			effect, b := bellOf(t, w, id), belfryOf(t, w, id)
			assert.Nil(t, effect.SentAt)
			assert.Equal(t, int64(c.tries), effect.Attempts)
			assert.Equal(t, c.failed, b.Failed)
			if c.failed > 0 {
				assert.Equal(t, c.expiresAt, *effect.ExpiresAt, "it is never sent")
				assert.Contains(t, string(b.Last), `410 the device's token is gone"}`, "the workflow is told why")
			} else {
				assert.Equal(t, c.nextTry, effect.NextAttemptAt)
			}
		})
	}

	t.Run("RunWorkflow returns the error, as an EffectError", func(t *testing.T) {
		r, w, m := bellRunner(t, func(context.Context, db.WorkflowEffect) (any, error) {
			return nil, &db.EffectError{Err: gone, Permanent: true}
		})
		id := ringing(t, w, m, "site", belfry{}, 0)
		err := r.RunWorkflow(t.Context(), id, 0)
		failed, ok := errors.AsType[*db.EffectError](err)
		require.True(t, ok)
		assert.True(t, failed.Permanent)
		assert.ErrorIs(t, err, gone)
		assert.ErrorContains(t, err, "effect bell 2.0, try 1: 410")
		assert.Equal(t, 1, belfryOf(t, w, id).Failed, "the failed event was stepped in the same call")
	})

	t.Run("a sender that panics is a try that failed", func(t *testing.T) {
		r, w, m := bellRunner(t, func(context.Context, db.WorkflowEffect) (any, error) { panic("nil map") })
		id := ringing(t, w, m, "site", belfry{}, 0)
		require.NoError(t, r.Run(t.Context(), 0))
		effect := bellOf(t, w, id)
		assert.Equal(t, int64(1), effect.Attempts)
		assert.Contains(t, *effect.ResultJson, "panicked: nil map")
	})
}

// An effect of a kind that is not added to the runner, as after a rollback, is a try that failed: it waits, so the
// run does not read it again at each run, is not the run's error, and is sent when its kind is added
func TestWorkflowRunnerEffectWithNoSenderWaits(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	w, m := controlDB.Workflows, bellMachine(t)
	id := ringing(t, w, m, "site", belfry{}, 0)
	r := db.NewWorkflowRunner(w) // a runner with no bell
	require.NoError(t, r.Run(t.Context(), 1000))
	effect := bellOf(t, w, id)
	assert.Equal(t, int64(1), effect.Attempts)
	assert.Equal(t, int64(11_000), effect.NextAttemptAt)
	assert.Contains(t, *effect.ResultJson, "not added to the runner")
	due, err := w.Queries.DueWorkflowEffects(t.Context(), workflowdb.DueWorkflowEffectsParams{Now: 5000, Limit: 10})
	require.NoError(t, err)
	assert.Empty(t, due, "it is not at the head of the effects to send")

	at := int64(0)
	for range workflow.MaxTries + 2 { // it waits for a sender for more tries than an effect that has one
		at = bellOf(t, w, id).NextAttemptAt
		require.NoError(t, r.Run(t.Context(), at))
	}
	effect = bellOf(t, w, id)
	assert.Equal(t, int64(workflow.MaxTries+3), effect.Attempts)
	assert.Equal(t, at+db.EffectWaits[len(db.EffectWaits)-1].Milliseconds(), effect.NextAttemptAt)
	assert.Nil(t, effect.ExpiresAt, "it is not given up")

	rang := 0
	r, _, _ = bellRunnerOf(t, w, func(context.Context, db.WorkflowEffect) (any, error) { rang++; return nil, nil })
	require.NoError(t, r.Run(t.Context(), effect.NextAttemptAt))
	assert.Equal(t, 1, rang, "the runner that has its kind sends it")
	assert.Equal(t, 1, belfryOf(t, w, id).Rang)
}

// An effect that was sent is kept as sent though its event cannot be given, so it is not sent again at each run
func TestWorkflowRunnerKeepsASentEffectWhoseEventIsRefused(t *testing.T) {
	t.Run("a result larger than an event holds is given as truncated", func(t *testing.T) {
		sends := 0
		r, w, m := bellRunner(t, func(context.Context, db.WorkflowEffect) (any, error) {
			sends++
			return map[string]string{"big": strings.Repeat("x", 17_000)}, nil
		})
		id := ringing(t, w, m, "site", belfry{}, 0)
		for tick := range 3 {
			require.NoError(t, r.Run(t.Context(), int64(5000*(tick+1))))
		}
		assert.Equal(t, 1, sends)
		effect, b := bellOf(t, w, id), belfryOf(t, w, id)
		assert.Equal(t, int64(5000), *effect.SentAt)
		assert.Equal(t, int64(1), effect.Attempts)
		assert.Equal(t, 1, b.Rang, "the workflow that waits for the bell is told it rang")
		assert.JSONEq(t, `{"truncated": true, "size": 17010}`, string(b.Last))
	})

	t.Run("a result larger than the effect's column holds is not kept in the column", func(t *testing.T) {
		limit, ok := workflowdb.ColumnLimitOf("workflow_effects", "ResultJson")
		require.True(t, ok)
		size := limit.MaxLength // with the quotes, 2 more than the column holds
		r, w, m := bellRunner(t, func(context.Context, db.WorkflowEffect) (any, error) { return strings.Repeat("x", size), nil })
		id := ringing(t, w, m, "site", belfry{}, 0)
		require.NoError(t, r.Run(t.Context(), 0))
		effect := bellOf(t, w, id)
		assert.NotNil(t, effect.SentAt)
		assert.Nil(t, effect.ResultJson)
		events, err := w.Queries.CountWorkflowEvents(t.Context(), workflowdb.CountWorkflowEventsParams{WorkflowID: id})
		require.NoError(t, err)
		assert.Zero(t, events)
		assert.Equal(t, 1, belfryOf(t, w, id).Rang)

		r, w, m = bellRunner(t, func(context.Context, db.WorkflowEffect) (any, error) { return strings.Repeat("x", size-2), nil })
		id = ringing(t, w, m, "site", belfry{}, 0)
		require.NoError(t, r.Run(t.Context(), 0))
		assert.Len(t, *bellOf(t, w, id).ResultJson, size, "a result of all the column holds is kept")
	})

	t.Run("an event that a workflow with too many events refuses is not given", func(t *testing.T) {
		sends := 0
		var w *workflowdb.DB
		r, w, m := bellRunner(t, func(ctx context.Context, e db.WorkflowEffect) (any, error) {
			sends++
			for range db.MaxWorkflowEvents { // the workflow gets all the events it can hold while the bell is sent
				if err := db.AddWorkflowEvent(ctx, w, e.WorkflowID, "rang", nil, 0); err != nil {
					return nil, err
				}
			}
			return nil, nil
		})
		id := ringing(t, w, m, "site", belfry{}, 0)
		for tick := range 3 {
			require.NoError(t, r.Run(t.Context(), int64(5000*(tick+1))))
		}
		assert.Equal(t, 1, sends)
		assert.NotNil(t, bellOf(t, w, id).SentAt)
		assert.Equal(t, db.MaxWorkflowEvents, belfryOf(t, w, id).Rang, "each event it held was read, and the bell's own was not added")
	})
}

// A run that is stopped while it sends, as the server stops, marks nothing sent that was not, uses no try, and the
// next run sends it. A send that was done as the run stopped is kept, so it is not sent again.
func TestWorkflowRunnerStoppedWhileItSends(t *testing.T) {
	t.Run("a send that was stopped is not a try, and is sent by the next run", func(t *testing.T) {
		sends := 0
		inside := make(chan struct{})
		r, w, m := bellRunner(t, func(ctx context.Context, _ db.WorkflowEffect) (any, error) {
			if sends++; sends == 1 {
				close(inside)
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return nil, nil
		})
		id := ringing(t, w, m, "site", belfry{}, 0)
		ctx, stop := context.WithCancel(t.Context())
		go func() { <-inside; stop() }()
		start := time.Now()
		_ = r.Run(ctx, 0)
		assert.Less(t, time.Since(start), 5*time.Second)
		// The run returns when it is stopped, and its send ends a moment after: the next run does not send the
		// effects of a workflow that still has a send
		require.True(t, r.Wait(5*time.Second))
		effect := bellOf(t, w, id)
		assert.Nil(t, effect.SentAt)
		assert.Zero(t, effect.Attempts)
		assert.Zero(t, effect.NextAttemptAt)

		require.NoError(t, r.Run(t.Context(), 0))
		assert.Equal(t, 2, sends)
		assert.NotNil(t, bellOf(t, w, id).SentAt)
	})

	t.Run("a send that was done as the run stopped is kept", func(t *testing.T) {
		sends := 0
		var stop context.CancelFunc
		r, w, m := bellRunner(t, func(context.Context, db.WorkflowEffect) (any, error) {
			sends++
			stop() // the push service took the push, then the run was stopped
			return nil, nil
		})
		id := ringing(t, w, m, "site", belfry{}, 0)
		var ctx context.Context
		ctx, stop = context.WithCancel(t.Context())
		defer stop()
		_ = r.Run(ctx, 0)
		require.True(t, r.Wait(5*time.Second)) // the send is kept a moment after the run that was stopped returns
		assert.NotNil(t, bellOf(t, w, id).SentAt)
		require.NoError(t, r.Run(t.Context(), 5000))
		assert.Equal(t, 1, sends)
		assert.Equal(t, 1, belfryOf(t, w, id).Rang)
	})
}

// A send has its kind's time: after it the sender's context ends, and the try failed. A run waits for its sends only
// so long: a send that takes longer goes on, is not sent again by the runs after, and Wait waits for it.
func TestWorkflowRunnerSendTimeoutAndRunWait(t *testing.T) {
	t.Run("a sender that does not answer in the send's time is a try that failed", func(t *testing.T) {
		r, w, m := bellRunner(t, func(ctx context.Context, _ db.WorkflowEffect) (any, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		})
		r.SetSendTimeout(db.KindOf(m), 50*time.Millisecond)
		id := ringing(t, w, m, "site", belfry{}, 0)
		start := time.Now()
		require.NoError(t, r.Run(t.Context(), 0))
		assert.Less(t, time.Since(start), 5*time.Second)
		effect := bellOf(t, w, id)
		assert.Equal(t, int64(1), effect.Attempts)
		assert.Equal(t, int64(10_000), effect.NextAttemptAt)
		assert.Contains(t, *effect.ResultJson, "deadline exceeded")
	})

	t.Run("a run does not wait for a send longer than its time", func(t *testing.T) {
		db.SetMaxRunWait(t, 100*time.Millisecond)
		var sends atomic.Int32
		release := make(chan struct{})
		r, w, m := bellRunner(t, func(context.Context, db.WorkflowEffect) (any, error) {
			sends.Add(1)
			<-release
			return nil, nil
		})
		id := ringing(t, w, m, "site", belfry{}, 0)
		start := time.Now()
		require.NoError(t, r.Run(t.Context(), 0))
		assert.Less(t, time.Since(start), 5*time.Second, "the run returned, and the send goes on")
		require.NoError(t, r.Run(t.Context(), 0), "the next run does not wait for it, or send it again")
		assert.False(t, r.Wait(50*time.Millisecond))
		assert.Nil(t, bellOf(t, w, id).SentAt)

		close(release)
		require.True(t, r.Wait(5*time.Second))
		assert.Equal(t, int32(1), sends.Load())
		assert.NotNil(t, bellOf(t, w, id).SentAt)
		require.NoError(t, r.Run(t.Context(), 0))
		assert.Equal(t, 1, belfryOf(t, w, id).Rang, "the next run steps its event")
	})
}

// A kind with a send limit sends at most that many of its effects at one time. An effect with no place is not a try:
// a later run sends it.
func TestWorkflowRunnerSendLimit(t *testing.T) {
	db.SetMaxRunWait(t, 200*time.Millisecond)
	var sending, most atomic.Int32
	release := make(chan struct{})
	r, w, m := bellRunner(t, func(context.Context, db.WorkflowEffect) (any, error) {
		now := sending.Add(1)
		defer sending.Add(-1)
		for was := most.Load(); now > was && !most.CompareAndSwap(was, now); was = most.Load() {
		}
		<-release
		return nil, nil
	})
	r.SetSendLimit(db.KindOf(m), 2)
	ids := []string{}
	for _, site := range []string{"site1", "site2", "site3", "site4"} {
		ids = append(ids, ringing(t, w, m, site, belfry{}, 0))
	}
	require.NoError(t, r.Run(t.Context(), 0))
	assert.Equal(t, int32(2), most.Load())
	sent := 0
	for _, id := range ids {
		effect := bellOf(t, w, id)
		assert.Zero(t, effect.Attempts, "a send that had no place is not a try")
		if effect.SentAt != nil {
			sent++
		}
	}
	assert.Zero(t, sent)

	close(release)
	require.True(t, r.Wait(5*time.Second))
	require.NoError(t, r.Run(t.Context(), 0))
	require.True(t, r.Wait(5*time.Second))
	for _, id := range ids {
		assert.NotNil(t, bellOf(t, w, id).SentAt)
	}
	assert.Equal(t, int32(2), most.Load())
}

// Runs and RunWorkflows at one time, on a DB in a file as the server's is, send each effect one time and lose no
// event (run with -race)
func TestWorkflowRunnerConcurrentRunsSendEachEffectOnce(t *testing.T) {
	var mu sync.Mutex
	sent := map[string]int{}
	r, w, m := bellRunnerOf(t, workflowFileDB(t), func(_ context.Context, e db.WorkflowEffect) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		sent[e.WorkflowID+" "+e.Key]++
		return nil, nil
	})
	r.Clock = realClock
	ctx := t.Context()
	const workflows, rings = 40, 10
	var ids []string
	for i := range workflows {
		id, err := db.StartWorkflow(ctx, w, m, db.WorkflowOf{SiteID: fmt.Sprintf("s%d", i)}, belfry{}, realClock())
		require.NoError(t, err)
		ids = append(ids, id)
	}
	// With this many writers at one time a write can wait longer for the DB's write lock than its 5 seconds: that
	// write did nothing, so it is done again, and it is the only error there may be
	notBusy := func(err error) bool {
		if err != nil {
			assert.ErrorContains(t, err, "SQLITE_BUSY")
		}
		return err == nil
	}
	stop := make(chan struct{})
	var runs, ringers sync.WaitGroup
	for range 2 { // two crons at one time
		runs.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					notBusy(r.Run(ctx, realClock()))
					time.Sleep(time.Millisecond)
				}
			}
		})
	}
	for _, id := range ids {
		ringers.Go(func() {
			for i := range rings {
				for !notBusy(db.AddWorkflowEvent(ctx, w, id, "ring", nil, realClock())) {
				}
				if i%2 == 0 {
					notBusy(r.RunWorkflow(ctx, id, realClock()))
				}
			}
		})
	}
	ringers.Wait()
	close(stop)
	runs.Wait()
	require.NoError(t, r.Run(ctx, realClock()))
	require.NoError(t, r.Run(ctx, realClock()))
	assert.Len(t, sent, workflows*rings)
	for key, n := range sent {
		assert.Equal(t, 1, n, "effect %s", key)
	}
	for _, id := range ids {
		assert.Equal(t, rings, belfryOf(t, w, id).Rang, "each bell's rang event was read one time")
	}
}
