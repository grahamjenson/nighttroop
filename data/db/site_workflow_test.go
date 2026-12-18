package db_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/logsdb"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/s3utils"
	"nighttroop.t1d.nz/utils/sitelife"
	"nighttroop.t1d.nz/utils/testutils"
	"nighttroop.t1d.nz/utils/workflow"
)

// siteWorkflow is a site's workflow and the moves of its records, oldest first, as Explain writes them without times
func siteWorkflow(t *testing.T, controlDB *db.ControlDB, siteID string) (*workflowdb.Workflow, []string) {
	rows, err := controlDB.Workflows.Queries.SiteWorkflowsOfRange(t.Context(), workflowdb.SiteWorkflowsOfRangeParams{SiteID: siteID, Kind: "site",
		From: 0, To: time.Now().Add(time.Hour).UnixMilli(), Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1, "a site has one workflow")
	records, err := controlDB.Workflows.Queries.WorkflowRecords(t.Context(), workflowdb.WorkflowRecordsParams{WorkflowID: rows[0].ID, Limit: 100})
	require.NoError(t, err)
	m, err := sitelife.Machine()
	require.NoError(t, err)
	var lines []string
	for _, row := range slices.Backward(records) {
		var rec workflow.Record
		require.NoError(t, json.Unmarshal([]byte(row.RecordJson), &rec))
		for _, line := range m.Definition.Explain(rec) {
			lines = append(lines, line[len("2006-01-02 15:04:05: "):])
		}
	}
	return rows[0], lines
}

func siteState(t *testing.T, controlDB *db.ControlDB, siteID string) string {
	row, err := controlDB.Queries.GetSiteInAnyState(t.Context(), controldb.GetSiteInAnyStateParams{ID: siteID})
	require.NoError(t, err)
	return row.State
}

// A control admin disables a site, an archive of it fails and it stays disabled, an archive works, and a restore makes
// it live again. Each move writes the site's row, and the workflow's records say who asked and why.
func TestSiteWorkflow(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, siteID := t.Context(), site.SiteDB.Subdomain

	require.NoError(t, controlDB.MoveSite(ctx, siteID, "disable", "alice"))
	assert.Equal(t, "disabled", siteState(t, controlDB, siteID))
	assert.ErrorIs(t, controlDB.MoveSite(ctx, siteID, "disable", "alice"), db.ErrSiteNotMoved, "a disabled site is not disabled again")
	assert.ErrorIs(t, controlDB.MoveSite(ctx, siteID, "restore", "alice"), db.ErrSiteNotMoved, "only an archived site is restored")

	controlDB.SiteEffects.Upload = func(context.Context, string, s3utils.Retention, []string) error { return errors.New("S3 is down") }
	assert.ErrorContains(t, controlDB.MoveSite(ctx, siteID, "archive", "alice"), "S3 is down")
	assert.Equal(t, "disabled", siteState(t, controlDB, siteID))

	controlDB.SiteEffects.Upload = func(context.Context, string, s3utils.Retention, []string) error { return nil }
	require.NoError(t, controlDB.MoveSite(ctx, siteID, "archive", "alice"))
	assert.Equal(t, "archived", siteState(t, controlDB, siteID))
	require.NoError(t, controlDB.MoveSite(ctx, siteID, "restore", "bob"))
	assert.Equal(t, "live", siteState(t, controlDB, siteID))

	row, lines := siteWorkflow(t, controlDB, siteID)
	assert.Equal(t, "live", row.State)
	assert.Equal(t, []string{
		"the start moved to starting, as the workflow started",
		`starting moved to live, as the answer to "Which state is the site in?" is live: the site's row is live`,
		"live moved to disable, as the event disable",
		"disable moved to disabled, as it is done: by alice",
		"sent disable (2.0)",
		"disabled moved to archive, as the event archive",
		"archive moved to archiving, as it is done: by alice",
		"sent archive (3.0)",
		"archiving moved to archive_failed, as the event archive_failed",
		`archive_failed moved to disabled, as the answer to "Was the site live before the archive?" is no: ` +
			"cannot upload the archive of site " + siteID + ": S3 is down",
		"disabled moved to archive, as the event archive",
		"archive moved to archiving, as it is done: by alice",
		"sent archive (5.0)",
		"archiving moved to archived, as the event archived",
		"archived moved to restore, as the event restore",
		"restore moved to restoring, as it is done: by bob",
		"sent restore (7.0)",
		"restoring moved to restored, as the event restored",
		"restored moved to live, as it is done",
	}, lines)

	// Each move that was done is logged once, by who asked, newest first, after the site was made: the archive that
	// failed is not
	events, err := controlDB.Logs.Queries.SearchEvents(ctx, logsdb.SearchEventsParams{SiteID: &siteID, Search: new("site_"), Limit: 10})
	require.NoError(t, err)
	var logged []string
	for _, event := range events {
		attributes := ""
		if event.Attributes != nil {
			attributes = *event.Attributes
		}
		logged = append(logged, event.Name+" "+attributes)
	}
	assert.Equal(t, []string{`site_hydrated {"by":"bob"}`, `site_archived {"by":"alice"}`, `site_disabled {"by":"alice"}`, "site_created "}, logged)
}

// The site's admin deletes their live site, which archives it, and an archive that fails leaves it live
func TestSiteWorkflowArchivesALiveSite(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, siteID := t.Context(), site.SiteDB.Subdomain
	controlDB.SiteEffects.Upload = func(context.Context, string, s3utils.Retention, []string) error { return errors.New("S3 is down") }
	require.Error(t, controlDB.MoveSite(ctx, siteID, "archive", "site admin"))
	assert.Equal(t, "live", siteState(t, controlDB, siteID))
	row, _ := siteWorkflow(t, controlDB, siteID)
	assert.Equal(t, "live", row.State)

	controlDB.SiteEffects.Upload = func(context.Context, string, s3utils.Retention, []string) error { return nil }
	require.NoError(t, controlDB.MoveSite(ctx, siteID, "archive", "site admin"))
	assert.Equal(t, "archived", siteState(t, controlDB, siteID))
}

// A site with no workflow starts one in the state of its row, so a site disabled before the workflow is enabled
func TestSiteWorkflowStartsInTheStateOfTheRow(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, siteID := t.Context(), site.SiteDB.Subdomain
	_, err := controlDB.Queries.DisableSite(ctx, controldb.DisableSiteParams{ID: siteID})
	require.NoError(t, err)

	assert.ErrorIs(t, controlDB.MoveSite(ctx, siteID, "disable", "alice"), db.ErrSiteNotMoved)
	require.NoError(t, controlDB.MoveSite(ctx, siteID, "enable", "alice"))
	assert.Equal(t, "live", siteState(t, controlDB, siteID))
	_, lines := siteWorkflow(t, controlDB, siteID)
	assert.Contains(t, lines, `starting moved to disabled, as the answer to "Which state is the site in?" is disabled: the site's row is disabled`)
}

// An effect sent again, as after a stop, does nothing to a row already in the state it makes
func TestSiteWorkflowEffectsAreSentAgainSafely(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, siteID := t.Context(), site.SiteDB.Subdomain
	require.NoError(t, controlDB.MoveSite(ctx, siteID, "disable", "alice"))
	uploads := 0
	require.NoError(t, controlDB.ArchiveSite(ctx, siteID, func(context.Context, string, s3utils.Retention, []string) error { uploads++; return nil }))

	controlDB.SiteEffects.Upload = func(context.Context, string, s3utils.Retention, []string) error { uploads++; return nil }
	require.NoError(t, controlDB.MoveSite(ctx, siteID, "archive", "alice"))
	assert.Equal(t, 1, uploads, "the site was archived, so it is not archived again")
	row, _ := siteWorkflow(t, controlDB, siteID)
	assert.Equal(t, "archived", row.State)
}

// A site never used is deleted, with its push credentials, whose tokens are forgotten. Its workflow ends deleted, and
// is kept, though the site's other workflows are deleted with it. A deleted site has no workflow to move.
func TestSiteWorkflowDeletesAnUnusedSite(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, siteID := t.Context(), site.SiteDB.Subdomain
	credential, err := controlDB.Queries.CreatePushCredential(ctx, controldb.CreatePushCredentialParams{SiteID: &siteID, Name: "mine",
		Provider: "fcm", TeamOrProjectID: "project", SecretEnc: new("secret"), AppsJson: `["t1dcarer"]`, CreatedByIdentityName: "admin"})
	require.NoError(t, err)
	var forgotten []int64
	controlDB.SiteEffects.Forget = func(id int64) { forgotten = append(forgotten, id) }
	alarm, err := db.StartWorkflow(ctx, controlDB.Workflows, pingMachine(t), db.WorkflowOf{SiteID: siteID, IdentityID: 1}, pinged{}, 0)
	require.NoError(t, err)

	require.NoError(t, controlDB.MoveSite(ctx, siteID, "unused", ""))
	assert.Equal(t, "deleted", siteState(t, controlDB, siteID))
	assert.Equal(t, []int64{credential.ID}, forgotten)
	row, lines := siteWorkflow(t, controlDB, siteID)
	assert.Equal(t, "deleted", row.State)
	assert.NotNil(t, row.EndedAt)
	assert.Contains(t, lines, "live moved to delete, as the event unused")
	assert.Contains(t, lines, "delete moved to deleting, as it is done: it was never used")
	_, err = controlDB.Workflows.Queries.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: alarm})
	assert.Error(t, err, "the site's other workflows are deleted with it")

	assert.ErrorContains(t, controlDB.MoveSite(ctx, siteID, "enable", "alice"), `a site that is "deleted" has no workflow`)
}
