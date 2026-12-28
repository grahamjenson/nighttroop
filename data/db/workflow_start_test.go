package db_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/grahamjenson/nighttroop/modules/workflow"
	"github.com/grahamjenson/nighttroop/modules/workflow/examples"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/alarms/alarming"
	"nighttroop.t1d.nz/utils/testutils"
)

// A workflow with no site is a workflow of the server, as a control admin's link: a thing of the server has one
// open workflow of a kind, as a thing of a site does
func TestWorkflowOfTheServerStartsWithNoSite(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx, w := t.Context(), controlDB.Workflows
	m, err := examples.AlarmMachine()
	require.NoError(t, err)

	id, err := db.StartWorkflow(ctx, w, m, db.WorkflowOf{IdentityID: 1}, examples.Alarm{Below: 70}, 0)
	require.NoError(t, err)
	_, err = db.StartWorkflow(ctx, w, m, db.WorkflowOf{IdentityID: 1}, examples.Alarm{Below: 70}, 0)
	require.ErrorIs(t, err, db.ErrWorkflowOpen)
	again, err := db.AddWorkflowEventOrStart(ctx, w, m, db.WorkflowOf{IdentityID: 1}, "reading", nil, 0)
	require.NoError(t, err)
	require.Equal(t, id, again)

	open, err := w.Queries.OpenWorkflows(ctx, workflowdb.OpenWorkflowsParams{Kind: m.Definition.Name, Limit: 10})
	require.NoError(t, err)
	require.Len(t, open, 1)
	require.Empty(t, open[0].SiteID)
}

// A workflow's ID is its kind, "_" and 8 random letters and digits, which fits the ID column for the longest name a
// workflow can have, and is different each time
func TestWorkflowIDIsItsKindAndRandom(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx := t.Context()
	m, err := examples.AlarmMachine()
	require.NoError(t, err)

	id, err := db.StartWorkflow(ctx, controlDB.Workflows, m, db.WorkflowOf{SiteID: "abcdefgh", IdentityID: 1}, examples.Alarm{Below: 70}, 0)
	require.NoError(t, err)
	require.Regexp(t, `^`+m.Definition.Name+`_[A-Za-z0-9]{8}$`, id)

	longest := db.WorkflowID(strings.Repeat("a", workflow.MaxNameLength))
	require.Len(t, longest, 36)
	require.NotEqual(t, longest, db.WorkflowID(strings.Repeat("a", workflow.MaxNameLength)))
}

// An event trigger with a when starts a workflow only of the payloads that its when says: a check with no alarm
// whose rule is true starts no alarming workflow, and a check with one does. A workflow that is open gets each check.
func TestAnEventStartsAWorkflowOnlyWhenItsWhenSaysSo(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx, w, of := t.Context(), controlDB.Workflows, db.WorkflowOf{SiteID: "site", IdentityID: 1}
	m, err := alarming.Machine()
	require.NoError(t, err)
	check := func(active ...alarms.Type) (string, error) {
		payload, err := json.Marshal(alarming.Check{On: []alarms.Type{alarms.Low}, Active: active})
		require.NoError(t, err)
		return db.AddWorkflowEventOrStart(ctx, w, m, of, "check", payload, 0)
	}
	id, err := check()
	require.NoError(t, err)
	require.Empty(t, id, "no alarm is active, so no workflow starts")
	started, err := check(alarms.Low)
	require.NoError(t, err)
	require.NotEmpty(t, started)
	id, err = check()
	require.NoError(t, err)
	require.Equal(t, started, id, "the open workflow gets a check with no alarm active")
}

// Each workflow that the server runs says in its YAML what starts it (triggers:), so its diagram shows it, and no
// workflow starts for a cause that only the Go code has
func TestEachWorkflowOfTheServerSaysWhatStartsIt(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	definitions := controlDB.WorkflowRunner.Definitions()
	require.NotEmpty(t, definitions)
	for _, d := range definitions {
		require.NotNil(t, d.Triggers, "workflow %s has no triggers", d.Name)
	}
}

// Each workflow of the server says in its YAML how long it is kept after it ends, so the trim deletes none by a time
// that only Go has
func TestEachWorkflowOfTheServerSaysHowLongItIsKept(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	kept := map[string]time.Duration{}
	for keep, kinds := range controlDB.WorkflowRunner.Kept() {
		for _, kind := range kinds {
			kept[kind] = keep
		}
	}
	for _, d := range controlDB.WorkflowRunner.Definitions() {
		require.NotZero(t, kept[d.Name], "workflow %s has no keep", d.Name)
	}
	require.Equal(t, 72*time.Hour, kept["trim_logs"])
	require.Equal(t, 2160*time.Hour, kept["alarming"])
}
