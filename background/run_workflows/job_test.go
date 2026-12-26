package run_workflows_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grahamjenson/nighttroop/modules/workflow"
	"nighttroop.t1d.nz/background/run_workflows"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/testutils"
)

type scheduler map[string]func(context.Context) error

func (s scheduler) AddFunc(name string, _ string, cmd func(context.Context) error) { s[name] = cmd }
func (s scheduler) AddFuncSoon(name string, _, _ time.Duration, cmd func(context.Context) error) {
	s[name] = cmd
}

const wait = `
name: wait
version: 1
start: waiting
effects:
  ring:
    description: A bell rings
states:
  waiting:
    after: 1ms
    then: ring
  ring:
    task: ring
    effects: [ring]
    next:
      rang: done
  done:
    end: true
`

type nothing struct{}

// The job steps the workflows of the server's runner whose wait ended, and sends their effects
func TestRunWorkflows(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	m, err := workflow.Load([]byte(wait), workflow.Funcs[nothing]{Tasks: map[string]workflow.Task[nothing]{
		"ring": func(*nothing, workflow.Input) (workflow.Result, error) {
			return workflow.Result{Outcome: "rang", Sends: []workflow.Send{{Effect: "ring"}}}, nil
		},
	}})
	require.NoError(t, err)
	rang := 0
	require.NoError(t, controlDB.WorkflowRunner.Add(db.KindOf(m), map[string]db.SendEffect{
		"ring": func(context.Context, db.WorkflowEffect) (any, error) { rang++; return nil, nil },
	}))
	id, err := db.StartWorkflow(t.Context(), controlDB.Workflows, m, db.WorkflowOf{SiteID: "site"}, nothing{}, time.Now().Add(-time.Second).UnixMilli())
	require.NoError(t, err)

	jobs := scheduler{}
	run_workflows.SetupCron(jobs, controlDB)
	require.NoError(t, jobs["RunWorkflows"](t.Context()))
	row, err := controlDB.Workflows.Queries.GetWorkflow(t.Context(), workflowdb.GetWorkflowParams{ID: id})
	require.NoError(t, err)
	assert.Equal(t, "done", row.State)
	assert.Equal(t, 1, rang)
}
