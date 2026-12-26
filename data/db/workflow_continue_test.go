package db_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grahamjenson/nighttroop/modules/workflow"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/testutils"
)

// ticker counts ticks, and is renewed at each second one
const ticker = `
name: ticker
version: 1
start: starting
events:
  tick:
    label: A tick
    description: A tick
states:
  starting:
    task: starting
    next:
      ticking: ticking
  ticking:
    on:
      tick: count
    after: 1h
    then: renewed
  count:
    question: Is it the second tick?
    task: count
    next:
      "no": ticking
      "yes": renewed
  renewed:
    end: true
    continue: true
    forget: true
`

type ticks struct {
	Ticks   int `json:"ticks"`
	Started int `json:"started"`
}

func tickerMachine(t *testing.T, version string) *workflow.Machine[ticks] {
	return tickerOf(t, strings.Replace(ticker, "version: 1", "version: "+version, 1))
}

func tickerOf(t *testing.T, yml string) *workflow.Machine[ticks] {
	m, err := workflow.Load([]byte(yml), workflow.Funcs[ticks]{Tasks: map[string]workflow.Task[ticks]{
		"starting": func(c *ticks, _ workflow.Input) (workflow.Result, error) {
			c.Started++
			return workflow.Result{Outcome: "ticking"}, nil
		},
		"count": func(c *ticks, _ workflow.Input) (workflow.Result, error) {
			c.Ticks++
			if c.Ticks%2 == 0 {
				return workflow.Result{Outcome: "yes"}, nil
			}
			return workflow.Result{Outcome: "no"}, nil
		},
	}})
	require.NoError(t, err)
	return m
}

// A workflow that ends in a state that continues goes on in a new workflow of the same thing, by the newest version of
// its kind, with its context and the events it did not read. The thing keeps the workflow that continued last, and
// those before it are deleted.
func TestWorkflowContinuesAsNew(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx, w := t.Context(), controlDB.Workflows
	r := db.NewWorkflowRunner(w)
	v1, v2 := tickerMachine(t, "1"), tickerMachine(t, "2")
	require.NoError(t, r.Add(db.KindOf(v1), map[string]db.SendEffect{}))
	require.NoError(t, r.Add(db.KindOf(v2), map[string]db.SendEffect{}))
	of := db.WorkflowOf{SiteID: "site"}
	first, err := db.StartWorkflow(ctx, w, v1, of, ticks{}, 0)
	require.NoError(t, err)
	for at := range int64(3) {
		require.NoError(t, db.AddWorkflowEvent(ctx, w, first, "tick", nil, at+1))
	}
	require.NoError(t, r.Run(ctx, 10))
	require.NoError(t, r.Run(ctx, 10))

	workflows := func() []*workflowdb.Workflow {
		rows, err := w.Queries.SiteWorkflowsOfRange(ctx, workflowdb.SiteWorkflowsOfRangeParams{SiteID: "site", Kind: "ticker", From: 0, To: 100, Limit: 10})
		require.NoError(t, err)
		return rows
	}
	context := func(row *workflowdb.Workflow) ticks {
		var c ticks
		require.NoError(t, json.Unmarshal([]byte(row.ContextJson), &c))
		return c
	}
	rows := workflows()
	require.Len(t, rows, 2)
	ended, open := rows[1], rows[0]
	if ended.ID != first {
		ended, open = open, ended
	}
	assert.Equal(t, "renewed", ended.State)
	assert.NotNil(t, ended.EndedAt)
	assert.Nil(t, open.EndedAt)
	assert.Equal(t, int64(2), open.Version, "it goes on by the newest version")
	assert.Equal(t, "ticking", open.State)
	assert.Equal(t, ticks{Ticks: 3, Started: 2}, context(open), "it has the context, and read the tick the first did not")

	require.NoError(t, db.AddWorkflowEvent(ctx, w, open.ID, "tick", nil, 20))
	require.NoError(t, r.Run(ctx, 30))
	rows = workflows()
	require.Len(t, rows, 2, "the workflow that continued before the last one is deleted")
	ids := []string{rows[0].ID, rows[1].ID}
	assert.NotContains(t, ids, first)
	assert.Contains(t, ids, open.ID)
}

// A workflow whose wait on time ends it before it reads an event gives the event to the workflow that goes on from it.
// With no forget, the workflows that continued before stay, as a page reads their records.
func TestWorkflowContinuesWithTheEventItDidNotRead(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx, w := t.Context(), controlDB.Workflows
	r := db.NewWorkflowRunner(w)
	m := tickerOf(t, strings.Replace(ticker, "    forget: true\n", "", 1))
	require.NoError(t, r.Add(db.KindOf(m), map[string]db.SendEffect{}))
	of := db.WorkflowOf{SiteID: "site"}
	hour := time.Hour.Milliseconds()
	first, err := db.StartWorkflow(ctx, w, m, of, ticks{}, 0)
	require.NoError(t, err)
	require.NoError(t, db.AddWorkflowEvent(ctx, w, first, "tick", nil, 2*hour))
	require.NoError(t, r.Run(ctx, 2*hour))
	require.NoError(t, r.Run(ctx, 2*hour))
	workflows := func() (open *workflowdb.Workflow, all []*workflowdb.Workflow) {
		rows, err := w.Queries.SiteWorkflowsOfRange(ctx, workflowdb.SiteWorkflowsOfRangeParams{SiteID: "site", Kind: "ticker", From: 0, To: 10 * hour, Limit: 10})
		require.NoError(t, err)
		for _, row := range rows {
			if row.EndedAt == nil {
				open = row
			}
		}
		return open, rows
	}
	open, _ := workflows()
	require.NotNil(t, open)
	assert.NotEqual(t, first, open.ID)
	var c ticks
	require.NoError(t, json.Unmarshal([]byte(open.ContextJson), &c))
	assert.Equal(t, ticks{Ticks: 1, Started: 2}, c, "the new workflow read the tick")

	require.NoError(t, r.Run(ctx, 4*hour))
	require.NoError(t, r.Run(ctx, 6*hour))
	_, rows := workflows()
	assert.Len(t, rows, 4, "each renews after an hour, and none is deleted")
}
