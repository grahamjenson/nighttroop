package db_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/testutils"
)

// The runner starts the job that deletes the expired notices by its schedule, each 10 minutes: its workflow deletes
// the notices past their time, keeps the ones still to show, and ends with how many it deleted
func TestExpiredNoticesAreDeletedByTheirSchedule(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx, q, r := t.Context(), controlDB.Queries, controlDB.WorkflowRunner
	for message, expires := range map[string]time.Duration{"over an hour ago": -time.Hour, "over a second ago": -time.Second, "in an hour": time.Hour} {
		_, err := q.CreateNotice(ctx, controldb.CreateNoticeParams{Message: message, Level: "info", SiteIdsJson: "[]", ChannelsJson: `["site_banner"]`,
			ExpiresAt: time.Now().Add(expires).UnixMilli(), CreatedByIdentityName: "admin"})
		require.NoError(t, err)
	}
	r.Clock = nil // each send is at the run's time, so the test gives the times
	const minute = int64(60_000)
	ran := func() []*workflowdb.Workflow {
		rows, err := controlDB.Workflows.Queries.SiteWorkflowsOfRange(ctx, workflowdb.SiteWorkflowsOfRangeParams{Kind: "delete_expired_notices", To: 1 << 50, Limit: 10})
		require.NoError(t, err)
		return rows
	}

	require.NoError(t, r.Run(ctx, 0))
	require.NoError(t, r.Run(ctx, 9*minute))
	require.Empty(t, ran(), "not before 10 minutes")
	kept, err := q.AllNotices(ctx)
	require.NoError(t, err)
	require.Len(t, kept, 3)

	require.NoError(t, r.Run(ctx, 10*minute))
	require.Len(t, ran(), 1)
	require.Equal(t, "done", ran()[0].State)
	kept, err = q.AllNotices(ctx)
	require.NoError(t, err)
	require.Len(t, kept, 1)
	require.Equal(t, "in an hour", kept[0].Message)
	effect, err := controlDB.Workflows.Queries.GetWorkflowEffect(ctx, workflowdb.GetWorkflowEffectParams{WorkflowID: ran()[0].ID, EffectKey: "1.0"})
	require.NoError(t, err)
	require.JSONEq(t, `{"deleted":2}`, *effect.ResultJson)
}
