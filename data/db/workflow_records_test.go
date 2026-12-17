package db_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/testutils"
	"nighttroop.t1d.nz/utils/workflow"
)

// addToBox moves a box n times by an add, each a minute after the last, from the time at, and is the time after
func addToBox(t *testing.T, w *workflowdb.DB, m *workflow.Machine[box], id string, at int64, n int) int64 {
	t.Helper()
	for range n {
		at += workflowMinute / 2 // before its wait ends, so each step is one move by the add
		require.NoError(t, db.AddWorkflowEvent(t.Context(), w, id, "add", nil, at))
		moved, err := db.StepWorkflow(t.Context(), w, m, id, at)
		require.NoError(t, err)
		require.Equal(t, 1, moved)
	}
	return at
}

// recordsOf are a workflow's records, newest first, and the bytes the records of every workflow take in the DB
func recordsOf(t *testing.T, w *workflowdb.DB, id string) ([]*workflowdb.WorkflowRecord, int64) {
	t.Helper()
	rows, err := w.Queries.WorkflowRecords(t.Context(), workflowdb.WorkflowRecordsParams{WorkflowID: id, Limit: 100_000})
	require.NoError(t, err)
	sizes, err := w.TableSizes(t.Context())
	require.NoError(t, err)
	for _, size := range sizes {
		if size.Name == "workflow_records" {
			return rows, size.Bytes
		}
	}
	return rows, 0
}

// A workflow that is open and moves each minute keeps only its newest records, so a day of it takes no more of the DB
// than 100 minutes of it. The records it keeps are its last moves, each one explained, and it is where its steps left it.
func TestAnOpenWorkflowKeepsOnlyItsNewestRecords(t *testing.T) {
	_, w, m, _ := boxRunner(t, bellSent)
	id, err := db.StartWorkflow(t.Context(), w, m, db.WorkflowOf{SiteID: "site", IdentityID: 1}, box{}, 0)
	require.NoError(t, err)
	const day = 1440
	addToBox(t, w, m, id, 0, db.MaxWorkflowRecords-1)
	rows, bytes := recordsOf(t, w, id)
	require.Equal(t, db.MaxWorkflowRecords, len(rows), "each record is kept up to the most it keeps, the start too")
	assert.Equal(t, int64(1), rows[len(rows)-1].Seq)
	t.Logf("%d steps: %d records, %d bytes of the DB", db.MaxWorkflowRecords, len(rows), bytes)

	addToBox(t, w, m, id, int64(db.MaxWorkflowRecords)*workflowMinute, day-db.MaxWorkflowRecords+1)
	rows, bytes = recordsOf(t, w, id)
	t.Logf("%d steps: %d records, %d bytes of the DB", day+1, len(rows), bytes)
	require.Equal(t, db.MaxWorkflowRecords, len(rows))
	row := workflowRow(t, w, id)
	assert.Equal(t, int64(day+1), row.Seq)
	assert.Equal(t, day, boxOf(t, w, id).Adds, "the workflow is where each of its steps left it")
	for i, kept := range rows {
		require.Equal(t, row.Seq-int64(i), kept.Seq, "the newest records, with none left out")
		var rec workflow.Record
		require.NoError(t, json.Unmarshal([]byte(kept.RecordJson), &rec))
		lines := m.Definition.Explain(rec)
		require.Len(t, lines, 2)
		assert.Contains(t, lines[0], "waiting moved to add, as the event add")
	}
}

// A workflow that has more records than it keeps, from before it kept only the newest, loses 100 of the oldest at each
// step, so no step deletes more than that, until it has what it keeps
func TestAWorkflowWithTooManyRecordsLosesThemABatchAStep(t *testing.T) {
	_, w, m, _ := boxRunner(t, bellSent)
	ctx, q := t.Context(), w.Queries
	id, err := db.StartWorkflow(ctx, w, m, db.WorkflowOf{SiteID: "site"}, box{}, 0)
	require.NoError(t, err)
	const had = 350
	for seq := int64(2); seq <= had; seq++ {
		require.NoError(t, q.CreateWorkflowRecord(ctx, workflowdb.CreateWorkflowRecordParams{WorkflowID: id, Seq: seq, FromState: "waiting",
			ToState: "waiting", RecordJson: "{}", OccurredAt: 1}))
	}
	row := workflowRow(t, w, id)
	n, err := q.StepWorkflow(ctx, workflowdb.StepWorkflowParams{ID: id, Was: 1, State: row.State, ContextJson: row.ContextJson, Seq: had,
		EnteredAt: row.EnteredAt, WakeAt: row.WakeAt, UpdatedAt: 1})
	require.NoError(t, err)
	require.Equal(t, int64(1), n)

	at := int64(0)
	for _, want := range []int{251, 152, 100, 100} {
		at = addToBox(t, w, m, id, at, 1)
		rows, _ := recordsOf(t, w, id)
		require.Equal(t, want, len(rows))
		assert.Equal(t, workflowRow(t, w, id).Seq, rows[0].Seq, "the newest is kept")
	}
}

// A workflow that ended keeps its records, the record of its end too, and the trim deletes none of them, nor the
// newest records of a workflow that is open, until they are old. The records of another workflow are not deleted by
// the steps of one.
func TestTheRecordsOfAnEndedWorkflowAndTheNewestOfAnOpenOneAreKept(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	_, w, m, _ := boxRunnerOf(t, controlDB.Workflows, bellSent)
	ctx, now := t.Context(), time.Now()
	ids := map[string]string{}
	for i, name := range []string{"short and ended", "long and ended", "open"} {
		id, err := db.StartWorkflow(ctx, w, m, db.WorkflowOf{SiteID: "site", IdentityID: int64(i)}, box{}, now.UnixMilli())
		require.NoError(t, err)
		ids[name] = id
	}
	at := addToBox(t, w, m, ids["short and ended"], now.UnixMilli(), 3)
	at = addToBox(t, w, m, ids["long and ended"], at, db.MaxWorkflowRecords+50)
	at = addToBox(t, w, m, ids["open"], at, db.MaxWorkflowRecords+50)
	for _, name := range []string{"short and ended", "long and ended"} {
		require.NoError(t, db.AddWorkflowEvent(ctx, w, ids[name], "stop", nil, at))
		_, err := db.StepWorkflow(ctx, w, m, ids[name], at)
		require.NoError(t, err)
		require.NotNil(t, workflowRow(t, w, ids[name]).EndedAt)
	}

	deleted, err := controlDB.TrimAlarmTransitions(ctx, time.UnixMilli(at))
	require.NoError(t, err)
	assert.Zero(t, deleted)
	for name, want := range map[string]int{"short and ended": 5, "long and ended": db.MaxWorkflowRecords, "open": db.MaxWorkflowRecords} {
		rows, _ := recordsOf(t, w, ids[name])
		require.Equal(t, want, len(rows), name)
		assert.Equal(t, workflowRow(t, w, ids[name]).Seq, rows[0].Seq, name)
		if name != "open" {
			assert.Equal(t, "done", rows[0].ToState, name)
		}
	}

	deleted, err = controlDB.TrimAlarmTransitions(ctx, time.UnixMilli(at).AddDate(0, 0, db.TransitionDays+1))
	require.NoError(t, err)
	assert.Equal(t, int64(2+db.MaxWorkflowRecords), deleted, "the 2 workflows that ended, and each record of the open one")
}

// The delete of a step reads only the records of its own workflow, by their key: with many records of another
// workflow it takes much less than a read of them does. A query plan would show the same, but a test runs no SQL of
// its own.
func TestTheDeleteOfAStepDoesNotReadEachRecord(t *testing.T) {
	_, w, m, _ := boxRunner(t, bellSent)
	ctx := t.Context()
	const many = 20_000
	ids := make([]string, 2)
	for i := range ids {
		id, err := db.StartWorkflow(ctx, w, m, db.WorkflowOf{SiteID: "site", IdentityID: int64(i)}, box{}, 0)
		require.NoError(t, err)
		ids[i] = id
	}
	tx, err := w.SQLiteDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	for seq := int64(2); seq <= many; seq++ {
		require.NoError(t, w.Queries.WithTx(tx).CreateWorkflowRecord(ctx, workflowdb.CreateWorkflowRecordParams{WorkflowID: ids[0], Seq: seq,
			FromState: "waiting", ToState: "waiting", RecordJson: fmt.Sprintf(`{"fill":"%0900d"}`, seq), OccurredAt: 1}))
	}
	require.NoError(t, tx.Commit())

	const times = 20
	start := time.Now()
	for range times {
		rows, err := w.Queries.WorkflowRecords(ctx, workflowdb.WorkflowRecordsParams{WorkflowID: ids[0], Limit: many})
		require.NoError(t, err)
		require.Equal(t, many, len(rows))
	}
	each := time.Since(start)
	start = time.Now()
	for range times {
		n, err := w.Queries.DeleteWorkflowRecordsUpTo(ctx, workflowdb.DeleteWorkflowRecordsUpToParams{WorkflowID: ids[1], Seq: 0})
		require.NoError(t, err)
		require.Zero(t, n)
	}
	one := time.Since(start)
	t.Logf("%d records of another workflow: a read of each %v, the delete of a step %v", many, each/times, one/times)
	assert.Less(t, one, each/10)
	rows, _ := recordsOf(t, w, ids[0])
	assert.Equal(t, many, len(rows), "the records of another workflow are not deleted")
}
