package db_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grahamjenson/nighttroop/modules/workflow"
	"github.com/grahamjenson/nighttroop/modules/workflow/examples"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/utils/testutils"
)

const (
	minute = int64(time.Minute / time.Millisecond)
	hour   = 60 * minute
)

// alarmClock waits 1 minute, then rings, which fails while broken
const alarmClock = `
name: alarm_clock
version: 1
start: sleeping
states:
  sleeping:
    after: 1m
    then: ring
  ring:
    task: ring
    next:
      rang: done
  done:
    end: true
`

// A workflow whose wait ended, and whose step fails at each run, is late 5 minutes after its time, and not before. It
// is no more late when a run steps it. Each run that ends is the time of the last run.
func TestWorkflowHealthCountsAWorkflowThatStaysDue(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	broken := true
	m, err := workflow.Load([]byte(alarmClock), workflow.Funcs[nothing]{Tasks: map[string]workflow.Task[nothing]{
		"ring": func(*nothing, workflow.Input) (workflow.Result, error) {
			if broken {
				return workflow.Result{}, errors.New("no bell")
			}
			return workflow.Result{Outcome: "rang"}, nil
		},
	}})
	require.NoError(t, err)
	r := db.NewWorkflowRunner(controlDB.Workflows)
	require.NoError(t, r.Add(db.KindOf(m), nil))
	made := r.Health()
	assert.InDelta(t, time.Now().UnixMilli(), made.RanAt, 60_000, "a runner that ran nothing is late 5 minutes after it was made")
	assert.Equal(t, "ok", made.Status(made.RanAt+5*minute))
	assert.Equal(t, "late", made.Status(made.RanAt+5*minute+1))

	_, err = db.StartWorkflow(t.Context(), controlDB.Workflows, m, db.WorkflowOf{SiteID: "site"}, nothing{}, 0)
	require.NoError(t, err)
	require.NoError(t, r.Run(t.Context(), 30_000))
	assert.Equal(t, db.WorkflowHealth{RanAt: 30_000}, r.Health(), "its wait has not ended")

	require.Error(t, r.Run(t.Context(), 6*minute), "its step fails")
	assert.Equal(t, db.WorkflowHealth{RanAt: 6 * minute}, r.Health(), "it is due for 5 minutes, which is not yet late")
	assert.Equal(t, "ok", r.Health().Status(6*minute))

	require.NoError(t, r.Run(t.Context(), 6*minute+1), "a step that failed at the end of a wait is not tried at the next run")
	assert.Equal(t, db.WorkflowHealth{RanAt: 6*minute + 1, Workflows: 1}, r.Health())
	assert.Equal(t, "stuck", r.Health().Status(6*minute+1))
	assert.Equal(t, "late", r.Health().Status(12*minute), "no run ended for more than 5 minutes")

	broken = false
	require.NoError(t, r.Run(t.Context(), 7*minute))
	assert.Equal(t, db.WorkflowHealth{RanAt: 7 * minute}, r.Health())
	assert.Equal(t, "ok", r.Health().Status(7*minute))
}

type nothing struct{}

// A workflow whose kind is not added keeps its event, and its effect waits for a sender: the workflow is late after
// 5 minutes and the effect after 1 hour, though each try gives the effect a later next attempt
func TestWorkflowHealthCountsAnEventNotReadAndAnEffectWithNoSender(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	r, ctx := db.NewWorkflowRunner(controlDB.Workflows), t.Context()
	id, err := db.StartWorkflow(ctx, controlDB.Workflows, pingMachine(t), db.WorkflowOf{SiteID: "site"}, pinged{}, 0)
	require.NoError(t, err)
	require.NoError(t, r.Run(ctx, 0), "no event is to read, and an effect that is not sent is not the run's error")
	require.NoError(t, db.AddWorkflowEvent(ctx, controlDB.Workflows, id, "stop", nil, minute))
	require.NoError(t, db.AddWorkflowEvent(ctx, controlDB.Workflows, id, "stop", nil, minute))

	require.Error(t, r.Run(ctx, 6*minute))
	assert.Equal(t, db.WorkflowHealth{RanAt: 6 * minute}, r.Health())
	require.Error(t, r.Run(ctx, 6*minute+1))
	assert.Equal(t, db.WorkflowHealth{RanAt: 6*minute + 1, Workflows: 1}, r.Health(), "one workflow, with two events")
	require.Error(t, r.Run(ctx, hour))
	assert.Equal(t, db.WorkflowHealth{RanAt: hour, Workflows: 1}, r.Health())
	require.Error(t, r.Run(ctx, hour+1))
	assert.Equal(t, db.WorkflowHealth{RanAt: hour + 1, Workflows: 1, Effects: 1}, r.Health())
	assert.Equal(t, "stuck", r.Health().Status(hour+1))

	// With its kind, the run steps the workflow to its end and sends the effect
	require.NoError(t, r.Add(db.KindOf(pingMachine(t)), map[string]db.SendEffect{
		"ping": func(context.Context, db.WorkflowEffect) (any, error) { return nil, nil },
	}))
	require.NoError(t, r.Run(ctx, 3*hour))
	assert.Equal(t, db.WorkflowHealth{RanAt: 3 * hour}, r.Health())
}

// An effect that is given up, and one that expired, is counted as failed. It does not make the workflows stuck, as
// its workflow got the failed event.
func TestWorkflowHealthCountsAnEffectThatFailed(t *testing.T) {
	r, w, m := connectorRunner(t, func(context.Context, db.WorkflowEffect) (any, error) {
		return nil, &db.EffectError{Err: errors.New("410 Gone"), Permanent: true}
	})
	_, err := db.StartWorkflow(t.Context(), w, m, db.WorkflowOf{SiteID: "site", Subject: "dexcom"}, examples.Connector{}, 0)
	require.NoError(t, err)
	require.NoError(t, r.Run(t.Context(), 0))
	require.NoError(t, r.Run(t.Context(), 2*hour))
	assert.Equal(t, db.WorkflowHealth{RanAt: 2 * hour, Failed: 1}, r.Health())
	assert.Equal(t, "ok", r.Health().Status(2*hour))
	require.NoError(t, r.Run(t.Context(), 24*hour))
	assert.Equal(t, db.WorkflowHealth{RanAt: 24 * hour, Failed: 1}, r.Health())
	require.NoError(t, r.Run(t.Context(), 24*hour+1))
	assert.Equal(t, db.WorkflowHealth{RanAt: 24*hour + 1}, r.Health(), "it failed more than 24 hours ago")
}

// A workflow whose step at the end of its wait fails is tried less often, not at each run: after 10 seconds, then 20,
// to 4 minutes at most, so a task that a deploy must correct does not log an error each 5 seconds. A step that passes
// is tried at once the next time.
func TestWorkflowRunnerTriesAFailedWaitLessOften(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	tries, broken := 0, true
	m, err := workflow.Load([]byte(alarmClock), workflow.Funcs[nothing]{Tasks: map[string]workflow.Task[nothing]{
		"ring": func(*nothing, workflow.Input) (workflow.Result, error) {
			if tries++; broken {
				return workflow.Result{}, errors.New("no bell")
			}
			return workflow.Result{Outcome: "rang"}, nil
		},
	}})
	require.NoError(t, err)
	r := db.NewWorkflowRunner(controlDB.Workflows)
	require.NoError(t, r.Add(db.KindOf(m), nil))
	_, err = db.StartWorkflow(t.Context(), controlDB.Workflows, m, db.WorkflowOf{SiteID: "site"}, nothing{}, 0)
	require.NoError(t, err)

	const second = int64(1000)
	at := 60 * second
	for try, wait := range []int64{10, 20, 40, 80, 160, 240, 240} {
		require.Error(t, r.Run(t.Context(), at), "try %d", try+1)
		require.NoError(t, r.Run(t.Context(), at+wait*second-1), "it is not tried before %d seconds", wait)
		require.Equal(t, try+1, tries)
		at += wait * second
	}
	broken = false
	require.NoError(t, r.Run(t.Context(), at))
	require.Equal(t, 8, tries, "it is tried when its time comes, and passes")

	// Another workflow that fails for the first time is tried at once
	broken = true
	_, err = db.StartWorkflow(t.Context(), controlDB.Workflows, m, db.WorkflowOf{SiteID: "other"}, nothing{}, at)
	require.NoError(t, err)
	require.Error(t, r.Run(t.Context(), at+60*second))
	require.Equal(t, 9, tries)
}
