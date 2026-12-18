package db_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/events"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/alarms/alarming"
	"nighttroop.t1d.nz/utils/testutils"
)

// An alarming workflow that version 1 opened, which sent each notify as an effect, runs on by version 1 until it ends.
// Its steps no longer send a notify, and its pages are told of each alarm that moved once, by the runner's OnMoved.
// A new workflow is version 2.
func TestAlarmingWorkflowOfVersion1RunsOn(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	controlDB.WorkflowRunner.Clock = nil
	ctx, siteID, now := t.Context(), site.SiteDB.Subdomain, time.Now().UnixMilli()
	var told []string
	cfg.Events.Subscribe(siteID, func(event events.Event) {
		if alarm, ok := event.Model.(*db.IdentityAlarm); ok {
			told = append(told, string(event.Action)+" "+string(alarm.Type))
		}
	})
	v1, err := alarming.MachineV1()
	require.NoError(t, err)
	id, err := db.StartWorkflow(ctx, controlDB.Workflows, v1, db.WorkflowOf{SiteID: siteID, IdentityID: 7}, alarming.Alarming{}, now)
	require.NoError(t, err)

	low := alarming.Check{On: []alarms.Type{alarms.UrgentLow}, Active: []alarms.Type{alarms.UrgentLow}}
	gave, err := controlDB.CheckAlarming(ctx, siteID, 7, nil, low, now)
	require.NoError(t, err)
	assert.Equal(t, id, gave, "the check is of the open workflow of version 1")
	assert.Equal(t, []string{"created urgent_low"}, told)
	records, err := controlDB.Workflows.Queries.WorkflowRecords(ctx, workflowdb.WorkflowRecordsParams{WorkflowID: id, Limit: 10})
	require.NoError(t, err)
	require.Len(t, records, 2, "its start and the check")
	assert.NotContains(t, records[0].RecordJson, `"notify"`, "the check sent no notify")
	assert.Contains(t, records[0].RecordJson, `"push"`)

	gave, err = controlDB.CheckAlarming(ctx, siteID, 8, nil, low, now)
	require.NoError(t, err)
	row, err := controlDB.Workflows.Queries.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: gave})
	require.NoError(t, err)
	assert.Equal(t, int64(2), row.Version)
	assert.Equal(t, []string{"created urgent_low", "created urgent_low"}, told)
}
