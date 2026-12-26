package db_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grahamjenson/nighttroop/modules/workflow"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/testutils"
)

// most is how many records a workflow keeps when its site has no control setting for it
const most = int(controldb.DefaultMaxWorkflowRecords)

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

// withRecords gives a workflow that just started the records of n steps, each at the time at, as if it had moved n
// times, so a test does not step it that many times
func withRecords(t *testing.T, w *workflowdb.DB, id string, n int, at int64) {
	t.Helper()
	ctx, row := t.Context(), workflowRow(t, w, id) // read first: a DB in memory has one connection
	tx, err := w.SQLiteDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	q := w.Queries.WithTx(tx)
	for seq := int64(2); seq <= int64(n); seq++ {
		require.NoError(t, q.CreateWorkflowRecord(ctx, workflowdb.CreateWorkflowRecordParams{WorkflowID: id, Seq: seq, FromState: "waiting",
			ToState: "waiting", RecordJson: "{}", OccurredAt: at}))
	}
	moved, err := q.StepWorkflow(ctx, workflowdb.StepWorkflowParams{ID: id, Was: 1, State: row.State, ContextJson: row.ContextJson, Seq: int64(n),
		EnteredAt: row.EnteredAt, WakeAt: row.WakeAt, UpdatedAt: at})
	require.NoError(t, err)
	require.Equal(t, int64(1), moved)
	require.NoError(t, tx.Commit())
}

// A workflow that is open keeps each record up to the most it keeps, the record of its start too. Then each step that
// moves it deletes its oldest record, so it keeps only its newest, with none left out, and it is where its steps
// left it.
func TestAnOpenWorkflowKeepsOnlyItsNewestRecords(t *testing.T) {
	_, w, m, _ := boxRunner(t, bellSent)
	id, err := db.StartWorkflow(t.Context(), w, m, db.WorkflowOf{SiteID: "site", IdentityID: 1}, box{}, 0)
	require.NoError(t, err)
	withRecords(t, w, id, most-1, 0)
	at := addToBox(t, w, m, id, 0, 1)
	rows, bytes := recordsOf(t, w, id)
	require.Equal(t, most, len(rows), "each record is kept up to the most it keeps")
	assert.Equal(t, int64(1), rows[len(rows)-1].Seq, "the record of its start too")

	const more = 3
	addToBox(t, w, m, id, at, more)
	rows, after := recordsOf(t, w, id)
	t.Logf("%d steps: %d bytes of the DB. %d steps: %d records, %d bytes", most, bytes, most+more, len(rows), after)
	require.Equal(t, most, len(rows))
	row := workflowRow(t, w, id)
	assert.Equal(t, int64(most+more), row.Seq)
	assert.Equal(t, 1+more, boxOf(t, w, id).Adds, "the workflow is where each of its steps left it")
	for i, kept := range rows {
		require.Equal(t, row.Seq-int64(i), kept.Seq, "the newest records, with none left out")
	}
	for _, kept := range rows[:1+more] {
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
	id, err := db.StartWorkflow(t.Context(), w, m, db.WorkflowOf{SiteID: "site"}, box{}, 0)
	require.NoError(t, err)
	withRecords(t, w, id, most+250, 0)

	at := int64(0)
	for _, want := range []int{most + 151, most + 52, most, most} {
		at = addToBox(t, w, m, id, at, 1)
		rows, _ := recordsOf(t, w, id)
		require.Equal(t, want, len(rows))
		assert.Equal(t, workflowRow(t, w, id).Seq, rows[0].Seq, "the newest is kept")
	}
}

// A workflow that ended keeps its records, the record of its end too, and the trim deletes none of them, nor the
// newest records of a workflow that is open, until they are old. A workflow with fewer records than it keeps has each
// one, and the steps of one workflow delete no record of another.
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
	for _, name := range []string{"long and ended", "open"} {
		withRecords(t, w, ids[name], most, at)
		at = addToBox(t, w, m, ids[name], at, 50)
	}
	for _, name := range []string{"short and ended", "long and ended"} {
		require.NoError(t, db.AddWorkflowEvent(ctx, w, ids[name], "stop", nil, at))
		_, err := db.StepWorkflow(ctx, w, m, ids[name], at)
		require.NoError(t, err)
		require.NotNil(t, workflowRow(t, w, ids[name]).EndedAt)
	}

	deleted, err := controlDB.TrimWorkflows(ctx, time.UnixMilli(at))
	require.NoError(t, err)
	assert.Zero(t, deleted)
	for name, want := range map[string]int{"short and ended": 5, "long and ended": most, "open": most} {
		rows, _ := recordsOf(t, w, ids[name])
		require.Equal(t, want, len(rows), name)
		assert.Equal(t, workflowRow(t, w, ids[name]).Seq, rows[0].Seq, name)
		if name != "open" {
			assert.Equal(t, "done", rows[0].ToState, name)
		}
	}

	deleted, err = controlDB.TrimWorkflows(ctx, time.UnixMilli(at).AddDate(0, 0, db.TransitionDays+1))
	require.NoError(t, err)
	assert.Equal(t, int64(2+most), deleted, "the 2 workflows that ended, and each record of the open one")
}

// The delete of a step reads only the records of its own workflow, by their key: with many records of another
// workflow it takes much less than a read of them does. A query plan would show the same, but a test runs no SQL of
// its own.
func TestTheDeleteOfAStepDoesNotReadEachRecord(t *testing.T) {
	_, w, m, _ := boxRunner(t, bellSent)
	ctx := t.Context()
	const many = 20_000 // more than a workflow keeps, as they were not added by a step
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

// runBox moves a box one time by an add, as the server's runner does, half a minute after at, and is that time
func runBox(t *testing.T, r *db.WorkflowRunner, w *workflowdb.DB, id string, at int64) int64 {
	t.Helper()
	at += workflowMinute / 2
	seq := workflowRow(t, w, id).Seq
	require.NoError(t, db.AddWorkflowEvent(t.Context(), w, id, "add", nil, at))
	require.NoError(t, r.RunWorkflow(t.Context(), id, at))
	require.Equal(t, seq+1, workflowRow(t, w, id).Seq, "the step is kept")
	return at
}

// newestRecords are how many records a workflow has, which must be its newest, with none left out
func newestRecords(t *testing.T, w *workflowdb.DB, id string) int {
	t.Helper()
	rows, _ := recordsOf(t, w, id)
	seq := workflowRow(t, w, id).Seq
	for i, kept := range rows {
		require.Equal(t, seq-int64(i), kept.Seq, "the newest records, with none left out")
	}
	return len(rows)
}

func setRecordsKept(t *testing.T, controlDB *db.ControlDB, siteID string, stored string) {
	t.Helper()
	found, err := controlDB.SetSiteControlSettings(t.Context(), siteID, stored)
	require.NoError(t, err)
	require.True(t, found)
}

// The workflows of a site keep the records that its control setting says, and those of a site with none set keep the
// default. A lower number deletes at most 100 of the oldest at each step, so a workflow far over it is not stopped
// and no step is a long write. A higher number deletes nothing. The newest records are never deleted.
func TestAWorkflowKeepsTheRecordsItsSiteIsSetToKeep(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	_, w, m, _ := boxRunnerOf(t, controlDB.Workflows, bellSent)
	r := controlDB.WorkflowRunner // the server's own runner, which reads the control settings
	require.NoError(t, r.Add(db.KindOf(m), map[string]db.SendEffect{"bell": bellSent}))
	ctx := t.Context()
	start := func(siteID string, records int) string {
		id, err := db.StartWorkflow(ctx, w, m, db.WorkflowOf{SiteID: siteID}, box{}, 0)
		require.NoError(t, err)
		withRecords(t, w, id, records, 0)
		return id
	}
	kept, err := controlDB.MaxWorkflowRecords(ctx, site.SiteDB.Subdomain)
	require.NoError(t, err)
	require.Equal(t, controldb.DefaultMaxWorkflowRecords, kept, "a site with none set keeps the default")

	id, other, none := start(site.SiteDB.Subdomain, 450), start("othersite", 450), start(site.SiteDB.Subdomain+"x", most+5)
	at := runBox(t, r, w, id, 0)
	require.Equal(t, 451, newestRecords(t, w, id), "under the default, each record is kept")

	setRecordsKept(t, controlDB, site.SiteDB.Subdomain, `{"max_workflow_records":100}`)
	for _, want := range []int{352, 253, 154, 100, 100, 100} {
		at = runBox(t, r, w, id, at)
		require.Equal(t, want, newestRecords(t, w, id), "at most 100 of the oldest are deleted at each step")
	}
	assert.Equal(t, 7, boxOf(t, w, id).Adds, "the workflow is where each of its steps left it")
	runBox(t, r, w, other, 0)
	assert.Equal(t, 451, newestRecords(t, w, other), "a workflow of another site keeps its records")
	runBox(t, r, w, none, 0)
	assert.Equal(t, most, newestRecords(t, w, none), "a workflow of a site with no row keeps the default")

	setRecordsKept(t, controlDB, site.SiteDB.Subdomain, `{"max_workflow_records":103}`)
	for _, want := range []int{101, 102, 103, 103} {
		at = runBox(t, r, w, id, at)
		require.Equal(t, want, newestRecords(t, w, id), "a higher number deletes nothing")
	}

	// The site's row is read at most once a minute: a change that is not made by SetSiteControlSettings is used later
	rows, err := controlDB.Queries.UpdateSiteControlSettings(ctx, controldb.UpdateSiteControlSettingsParams{ID: site.SiteDB.Subdomain, ControlSettingsJson: `{"max_workflow_records":100}`})
	require.NoError(t, err)
	require.Equal(t, int64(1), rows)
	at = runBox(t, r, w, id, at)
	require.Equal(t, 103, newestRecords(t, w, id))
	setRecordsKept(t, controlDB, site.SiteDB.Subdomain, `{}`)
	runBox(t, r, w, id, at)
	require.Equal(t, 104, newestRecords(t, w, id), "with none set again, the default")
}

// A workflow of a site that is set to keep fewer records than the default has the newest of them, which are what the
// pages read and Explain tells
func TestTheNewestRecordsOfALoweredSiteAreKeptAndExplained(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	r, w, m, _ := boxRunnerOf(t, controlDB.Workflows, bellSent)
	r.RecordsKept = controlDB.MaxWorkflowRecords
	setRecordsKept(t, controlDB, site.SiteDB.Subdomain, fmt.Sprintf(`{"max_workflow_records":%d}`, controldb.MinMaxWorkflowRecords))
	id, err := db.StartWorkflow(t.Context(), w, m, db.WorkflowOf{SiteID: site.SiteDB.Subdomain}, box{}, 0)
	require.NoError(t, err)
	at := int64(0)
	for range 105 {
		at = runBox(t, r, w, id, at)
	}
	require.Equal(t, 100, newestRecords(t, w, id))
	rows, _ := recordsOf(t, w, id)
	for _, kept := range rows {
		var rec workflow.Record
		require.NoError(t, json.Unmarshal([]byte(kept.RecordJson), &rec))
		require.Contains(t, m.Definition.Explain(rec)[0], "waiting moved to add, as the event add")
	}
}

// A step is kept when the delete of the old records fails after it: the workflow moves, its event is read, and its
// records are all there. The failure is logged one time with the workflow and its site. The next step whose delete
// does not fail deletes them.
func TestAStepIsKeptWhenTheDeleteOfItsOldRecordsFails(t *testing.T) {
	_, w, m, _ := boxRunner(t, bellSent)
	id, err := db.StartWorkflow(t.Context(), w, m, db.WorkflowOf{SiteID: "site", IdentityID: 1}, box{}, 0)
	require.NoError(t, err)
	withRecords(t, w, id, most, 0)
	var logged bytes.Buffer
	testutils.UseLogHandler(t, slog.NewTextHandler(&logged, nil))

	t.Run("the delete fails", func(t *testing.T) {
		db.FailDeleteOfOldWorkflowRecords(t, errors.New("database or disk is full"))
		addToBox(t, w, m, id, 0, 2) // each step is checked there: no error, and it moved
		assert.Equal(t, most+2, newestRecords(t, w, id), "no record is deleted, and none is lost")
		assert.Equal(t, 2, boxOf(t, w, id).Adds)
		assert.Zero(t, unreadEvents(t, w, id))
		assert.Equal(t, 2, bytes.Count(logged.Bytes(), []byte("level=WARN")), "one line for each step: %s", logged.String())
		for _, want := range []string{"Cannot delete the old records of a workflow", "workflow_id=" + id, "site_id=site", "database or disk is full"} {
			assert.Contains(t, logged.String(), want)
		}
	})
	logged.Reset()
	addToBox(t, w, m, id, workflowMinute, 1)
	assert.Equal(t, most, newestRecords(t, w, id), "the next step deletes them")
	assert.Empty(t, logged.String())
}

// A step is kept, and no record is deleted, when how many records the site keeps cannot be read: the site can be set
// to keep more than the default
func TestAStepIsKeptWhenTheRecordsItsSiteKeepsCannotBeRead(t *testing.T) {
	r, w, m, _ := boxRunner(t, bellSent)
	r.RecordsKept = func(context.Context, string) (int64, error) { return 0, errors.New("the control DB is closed") }
	id, err := db.StartWorkflow(t.Context(), w, m, db.WorkflowOf{SiteID: "site"}, box{}, 0)
	require.NoError(t, err)
	withRecords(t, w, id, most, 0)
	var logged bytes.Buffer
	testutils.UseLogHandler(t, slog.NewTextHandler(&logged, nil))
	runBox(t, r, w, id, 0)
	assert.Equal(t, most+1, newestRecords(t, w, id))
	assert.Contains(t, logged.String(), "the control DB is closed")
	assert.Contains(t, logged.String(), "workflow_id="+id)
}
