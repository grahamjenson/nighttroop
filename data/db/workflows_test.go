package db_test

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grahamjenson/nighttroop/modules/workflow"
	"github.com/grahamjenson/nighttroop/modules/workflow/examples"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/alarms/alarming"
	"nighttroop.t1d.nz/utils/testutils"
)

const workflowMinute = int64(60_000)

// A started alarm is one open workflow of its identity. An event is kept until a step reads it, a step keeps its
// record and effects, and the workflow is due again when its wait ends. Its records, as the DB keeps them, replay to
// where it is.
func TestWorkflowSteps(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx, w, q := t.Context(), controlDB.Workflows, controlDB.Workflows.Queries
	m, err := examples.AlarmMachine()
	require.NoError(t, err)
	of := db.WorkflowOf{SiteID: "site", IdentityID: 1}

	id, err := db.StartWorkflow(ctx, w, m, of, examples.Alarm{Below: 70}, 0)
	require.NoError(t, err)
	_, err = db.StartWorkflow(ctx, w, m, of, examples.Alarm{Below: 70}, 0)
	require.ErrorIs(t, err, db.ErrWorkflowOpen)

	require.NoError(t, db.AddWorkflowEvent(ctx, w, id, "reading", json.RawMessage(`{"glucose": 65}`), workflowMinute))
	assert.Equal(t, []string{id}, due(t, q, workflowMinute))
	moved, err := db.StepWorkflow(ctx, w, m, id, workflowMinute)
	require.NoError(t, err)
	assert.Equal(t, 1, moved)

	row, err := q.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: id})
	require.NoError(t, err)
	assert.Equal(t, "alarming", row.State)
	assert.Equal(t, 6*workflowMinute, *row.WakeAt)
	assert.JSONEq(t, `{"below": 70, "glucose": 65, "pushes": 1, "snoozed_until": 0,
		"periods": [{"started_at": 60000, "reason": "65 mg/dL is under 70"}]}`, row.ContextJson)

	t.Run("it is due again when its wait ends, and its step sends the push again", func(t *testing.T) {
		assert.Empty(t, due(t, q, 5*workflowMinute))
		assert.Equal(t, []string{id}, due(t, q, 6*workflowMinute))
		moved, err := db.StepWorkflow(ctx, w, m, id, 6*workflowMinute)
		require.NoError(t, err)
		assert.Equal(t, 1, moved)

		effects, err := q.DueWorkflowEffects(ctx, workflowdb.DueWorkflowEffectsParams{Now: 6 * workflowMinute, Limit: 10})
		require.NoError(t, err)
		var keys []string
		for _, effect := range effects {
			keys = append(keys, effect.Name+" "+effect.EffectKey)
		}
		assert.Equal(t, []string{"push 2.0", "push 3.0"}, keys)

		effects, err = q.DueWorkflowEffects(ctx, workflowdb.DueWorkflowEffectsParams{Now: 8 * workflowMinute, Limit: 10})
		require.NoError(t, err)
		require.Len(t, effects, 1, "the first push expired when the second was sent")
		assert.Equal(t, "3.0", effects[0].EffectKey)
		assert.Equal(t, 13*workflowMinute, *effects[0].ExpiresAt)
	})

	t.Run("its records replay to where it is", func(t *testing.T) {
		rows, err := q.WorkflowRecords(ctx, workflowdb.WorkflowRecordsParams{WorkflowID: id, Limit: 10})
		require.NoError(t, err)
		require.Len(t, rows, 3)
		var records []workflow.Record
		for _, row := range slices.Backward(rows) {
			var rec workflow.Record
			require.NoError(t, json.Unmarshal([]byte(row.RecordJson), &rec))
			records = append(records, rec)
		}
		start, _, err := m.Start(examples.Alarm{Below: 70}, 0)
		require.NoError(t, err)
		end, err := m.Replay(start, records[1:])
		require.NoError(t, err)
		row, err := q.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: id})
		require.NoError(t, err)
		assert.Equal(t, row.State, end.State)
		assert.Equal(t, row.Seq, end.Seq)
	})

	t.Run("it is open, and only a machine of its kind and version steps it", func(t *testing.T) {
		open, err := q.OpenWorkflows(ctx, workflowdb.OpenWorkflowsParams{Kind: "alarm", Limit: 10})
		require.NoError(t, err)
		require.Len(t, open, 1)
		assert.Equal(t, id, open[0].ID)

		email, err := examples.EmailMachine()
		require.NoError(t, err)
		_, err = db.StepWorkflow(ctx, w, email, id, 7*workflowMinute)
		assert.ErrorContains(t, err, "is alarm version 1, not email version 1")
	})
}

// An event whose step fails is deleted, with its error, and the events after it are still read
func TestWorkflowEventThatFails(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx, w := t.Context(), controlDB.Workflows
	m, err := examples.AlarmMachine()
	require.NoError(t, err)
	id, err := db.StartWorkflow(ctx, w, m, db.WorkflowOf{SiteID: "site", IdentityID: 1}, examples.Alarm{Below: 70}, 0)
	require.NoError(t, err)

	require.NoError(t, db.AddWorkflowEvent(ctx, w, id, "reading", json.RawMessage(`{"glucose": 5000}`), workflowMinute))
	require.NoError(t, db.AddWorkflowEvent(ctx, w, id, "reading", json.RawMessage(`{"glucose": 60}`), 2*workflowMinute))
	moved, err := db.StepWorkflow(ctx, w, m, id, 2*workflowMinute)
	assert.ErrorContains(t, err, "at most 1000 mg/dL")
	assert.Equal(t, 1, moved)
	assert.Empty(t, due(t, w.Queries, 2*workflowMinute))
}

// A workflow that moves to an end state ends: it takes no more events, is not due, and another can start
func TestWorkflowEnds(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx, w := t.Context(), controlDB.Workflows
	m, err := examples.EmailMachine()
	require.NoError(t, err)
	of := db.WorkflowOf{SiteID: "site"}
	id, err := db.StartWorkflow(ctx, w, m, of, examples.Email{}, 0)
	require.NoError(t, err)

	require.NoError(t, db.AddWorkflowEvent(ctx, w, id, "verified", nil, workflowMinute))
	_, err = db.StepWorkflow(ctx, w, m, id, workflowMinute)
	require.NoError(t, err)
	row, err := w.Queries.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: id})
	require.NoError(t, err)
	assert.Equal(t, "verified", row.State)
	assert.Equal(t, workflowMinute, *row.EndedAt)

	assert.ErrorIs(t, db.AddWorkflowEvent(ctx, w, id, "resend", nil, 2*workflowMinute), db.ErrWorkflowEnded)
	assert.Empty(t, due(t, w.Queries, 48*60*workflowMinute))
	_, err = db.StartWorkflow(ctx, w, m, of, examples.Email{}, 2*workflowMinute)
	assert.NoError(t, err)
}

// A workflow takes at most MaxWorkflowEvents not yet read, so no one can fill the DB with them
func TestWorkflowEventsLimit(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx, w := t.Context(), controlDB.Workflows
	m, err := examples.EmailMachine()
	require.NoError(t, err)
	id, err := db.StartWorkflow(ctx, w, m, db.WorkflowOf{SiteID: "site"}, examples.Email{}, 0)
	require.NoError(t, err)
	for range db.MaxWorkflowEvents {
		require.NoError(t, db.AddWorkflowEvent(ctx, w, id, "resend", nil, workflowMinute))
	}
	assert.ErrorIs(t, db.AddWorkflowEvent(ctx, w, id, "resend", nil, workflowMinute), db.ErrTooManyWorkflowEvents)
}

// Of two steps of a workflow at once, the one that keeps its step first moves it, and the other keeps nothing
func TestWorkflowMovedFirst(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx, w := t.Context(), controlDB.Workflows
	yml := "name: count\nversion: 1\nstart: waiting\nevents:\n  add:\n    label: Add one\n  stop:\n    label: Stop\nstates:\n" +
		"  waiting:\n    on:\n      add: add\n      stop: stopped\n    after: 24h\n    then: stopped\n  add:\n    task: add\n    next:\n      added: waiting\n  stopped:\n    end: true\n"
	var m *workflow.Machine[int]
	var id string
	inner := false
	m, err := workflow.Load([]byte(yml), workflow.Funcs[int]{Tasks: map[string]workflow.Task[int]{
		"add": func(n *int, _ workflow.Input) (workflow.Result, error) {
			*n++
			if !inner {
				// Another step of the workflow keeps its step while this one runs its task
				inner = true
				_, err := db.StepWorkflow(ctx, w, m, id, workflowMinute)
				require.NoError(t, err)
			}
			return workflow.Result{Outcome: "added"}, nil
		},
	}})
	require.NoError(t, err)
	id, err = db.StartWorkflow(ctx, w, m, db.WorkflowOf{SiteID: "site"}, 0, 0)
	require.NoError(t, err)
	require.NoError(t, db.AddWorkflowEvent(ctx, w, id, "add", nil, workflowMinute))

	_, err = db.StepWorkflow(ctx, w, m, id, workflowMinute)
	assert.ErrorIs(t, err, db.ErrWorkflowMoved)
	row, err := w.Queries.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: id})
	require.NoError(t, err)
	assert.Equal(t, "1", row.ContextJson)
	assert.Equal(t, int64(2), row.Seq)
}

// The workflows of an identity are deleted with it, and those that ended long ago are trimmed
func TestWorkflowsDeleted(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx, w := t.Context(), controlDB.Workflows
	m, err := examples.EmailMachine()
	require.NoError(t, err)
	now := time.Now()
	kept, err := db.StartWorkflow(ctx, w, m, db.WorkflowOf{SiteID: "site", IdentityID: 1}, examples.Email{}, now.UnixMilli())
	require.NoError(t, err)
	_, err = db.StartWorkflow(ctx, w, m, db.WorkflowOf{SiteID: "site", IdentityID: 2}, examples.Email{}, now.UnixMilli())
	require.NoError(t, err)
	old, err := db.StartWorkflow(ctx, w, m, db.WorkflowOf{SiteID: "site", IdentityID: 3}, examples.Email{}, now.AddDate(0, 0, -100).UnixMilli())
	require.NoError(t, err)
	require.NoError(t, db.AddWorkflowEvent(ctx, w, old, "verified", nil, now.AddDate(0, 0, -100).UnixMilli()))
	_, err = db.StepWorkflow(ctx, w, m, old, now.AddDate(0, 0, -100).UnixMilli())
	require.NoError(t, err)

	require.NoError(t, controlDB.DeleteSiteAlarms(ctx, "site", new(int64(2))))
	_, err = controlDB.TrimWorkflows(ctx, now)
	require.NoError(t, err)
	open, err := w.Queries.OpenWorkflows(ctx, workflowdb.OpenWorkflowsParams{Kind: "email", Limit: 10})
	require.NoError(t, err)
	require.Len(t, open, 1)
	assert.Equal(t, kept, open[0].ID)
	_, err = w.Queries.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: old})
	assert.Error(t, err)
}

// A page of a time reads the workflows of a kind of the site that were open in it, newest first
func TestSiteWorkflowsOfRange(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx, w := t.Context(), controlDB.Workflows
	email, err := examples.EmailMachine()
	require.NoError(t, err)
	alarm, err := examples.AlarmMachine()
	require.NoError(t, err)
	start := func(m *workflow.Machine[examples.Email], of db.WorkflowOf, at int64, endAt int64) string {
		id, err := db.StartWorkflow(ctx, w, m, of, examples.Email{}, at*workflowMinute)
		require.NoError(t, err)
		if endAt > 0 {
			require.NoError(t, db.AddWorkflowEvent(ctx, w, id, "verified", nil, endAt*workflowMinute))
			_, err = db.StepWorkflow(ctx, w, m, id, endAt*workflowMinute)
			require.NoError(t, err)
		}
		return id
	}
	ended := start(email, db.WorkflowOf{SiteID: "site", IdentityID: 1}, 0, 10)
	open := start(email, db.WorkflowOf{SiteID: "site", IdentityID: 2}, 20, 0)
	later := start(email, db.WorkflowOf{SiteID: "site", IdentityID: 1}, 50, 60)
	start(email, db.WorkflowOf{SiteID: "other", IdentityID: 1}, 20, 0)
	_, err = db.StartWorkflow(ctx, w, alarm, db.WorkflowOf{SiteID: "site", IdentityID: 3}, examples.Alarm{Below: 70}, 20*workflowMinute)
	require.NoError(t, err)

	for _, tc := range []struct {
		name     string
		from, to int64
		identity *int64
		ids      []string
	}{
		{"the workflows open in the time", 15, 55, nil, []string{later, open}},
		{"of one identity", 15, 55, new(int64(1)), []string{later}},
		{"one that ended in the time", 5, 15, nil, []string{ended}},
		{"none started after the time", 0, 0, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows, err := w.Queries.SiteWorkflowsOfRange(ctx, workflowdb.SiteWorkflowsOfRangeParams{SiteID: "site", Kind: "email",
				From: tc.from * workflowMinute, To: tc.to * workflowMinute, IdentityID: tc.identity, Limit: 10})
			require.NoError(t, err)
			var ids []string
			for _, row := range rows {
				ids = append(ids, row.ID)
			}
			assert.Equal(t, tc.ids, ids)
		})
	}
}

// A snooze before an alarm starts an alarming workflow, and a check at the same time adds to it, not a second one. Once
// it is over, the next event starts a new one.
func TestAddWorkflowEventOrStart(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx, w := t.Context(), controlDB.Workflows
	m, err := alarming.Machine()
	require.NoError(t, err)
	of := db.WorkflowOf{SiteID: "site", IdentityID: 1}
	snooze := json.RawMessage(`{"types": ["low"], "until": 600000, "reason": "site"}`)

	id, err := db.AddWorkflowEventOrStart(ctx, w, m, of, "snooze", snooze, 0)
	require.NoError(t, err)
	same, err := db.AddWorkflowEventOrStart(ctx, w, m, of, "check", json.RawMessage(`{"on": ["low"], "active": []}`), 0)
	require.NoError(t, err)
	assert.Equal(t, id, same)
	_, err = db.StepWorkflow(ctx, w, m, id, 0)
	require.NoError(t, err)
	row, err := w.Queries.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: id})
	require.NoError(t, err)
	assert.Equal(t, "snoozing", row.State, "the low is snoozed")

	require.NoError(t, db.AddWorkflowEvent(ctx, w, id, "check", json.RawMessage(`{"on": ["low"], "active": []}`), 11*workflowMinute))
	_, err = db.StepWorkflow(ctx, w, m, id, 11*workflowMinute)
	require.NoError(t, err)
	row, err = w.Queries.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: id})
	require.NoError(t, err)
	assert.Equal(t, "over", row.State, "the snooze expired")

	next, err := db.AddWorkflowEventOrStart(ctx, w, m, of, "snooze", snooze, 12*workflowMinute)
	require.NoError(t, err)
	assert.NotEqual(t, id, next)
}

// due are the workflows to step at a time: those with an event, then those whose wait has ended
func due(t *testing.T, q *workflowdb.Queries, now int64) []string {
	t.Helper()
	var ids []string
	events, err := q.DueWorkflowsByEvent(t.Context(), workflowdb.DueWorkflowsByEventParams{Limit: 10})
	require.NoError(t, err)
	for _, event := range events {
		ids = append(ids, event.WorkflowID)
	}
	waits, err := q.DueWorkflowsByWake(t.Context(), workflowdb.DueWorkflowsByWakeParams{Now: now, Limit: 10})
	require.NoError(t, err)
	for _, wait := range waits {
		ids = append(ids, wait.ID)
	}
	return ids
}

// An event that is not one of a workflow's triggers (triggers: events: in its YAML) starts no workflow
func TestAnEventThatIsNoTriggerStartsNoWorkflow(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx, w := t.Context(), controlDB.Workflows
	m, err := alarming.Machine()
	require.NoError(t, err)
	require.True(t, m.Definition.StartedBy("check"))
	require.True(t, m.Definition.StartedBy("snooze"))

	_, err = db.AddWorkflowEventOrStart(ctx, w, m, db.WorkflowOf{SiteID: "site", IdentityID: 1}, "pushed", nil, 0)
	require.ErrorContains(t, err, "event pushed is not one of its triggers")
	open, err := w.Queries.OpenWorkflows(ctx, workflowdb.OpenWorkflowsParams{Kind: m.Definition.Name, Limit: 10})
	require.NoError(t, err)
	require.Empty(t, open)
}
