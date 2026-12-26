package db_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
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
	"github.com/grahamjenson/nighttroop/modules/statemachine"
	"nighttroop.t1d.nz/utils/testutils"
	"github.com/grahamjenson/nighttroop/modules/workflow"
)

// siteWorkflows are a site's workflows, each with the moves of its records, oldest first, as Explain writes them
// without times, and its end state
func siteWorkflows(t *testing.T, controlDB *db.ControlDB, siteID string) []string {
	rows, err := controlDB.Workflows.Queries.SiteWorkflowsOfRange(t.Context(), workflowdb.SiteWorkflowsOfRangeParams{SiteID: siteID, Kind: "site",
		From: 0, To: time.Now().Add(time.Hour).UnixMilli(), Limit: 100})
	require.NoError(t, err)
	m, err := sitelife.Machine()
	require.NoError(t, err)
	var workflows []string
	for _, row := range rows {
		records, err := controlDB.Workflows.Queries.WorkflowRecords(t.Context(), workflowdb.WorkflowRecordsParams{WorkflowID: row.ID, Limit: 100})
		require.NoError(t, err)
		var lines []string
		for _, record := range slices.Backward(records) {
			var rec workflow.Record
			require.NoError(t, json.Unmarshal([]byte(record.RecordJson), &rec))
			for _, line := range m.Definition.Explain(rec) {
				lines = append(lines, line[len("2006-01-02 15:04:05: "):])
			}
		}
		ended := "open"
		if row.EndedAt != nil {
			ended = "ended"
		}
		workflows = append(workflows, row.State+" "+ended+": "+strings.Join(lines, "; "))
	}
	return workflows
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
	// The state machine refuses them before a workflow starts, so they leave no workflow
	assert.ErrorIs(t, controlDB.MoveSite(ctx, siteID, "restore", "alice"), statemachine.ErrNotAllowed)

	controlDB.SiteEffects.Upload = func(context.Context, string, s3utils.Retention, []string) error { return errors.New("S3 is down") }
	assert.ErrorContains(t, controlDB.MoveSite(ctx, siteID, "archive", "alice"), "S3 is down")
	assert.Equal(t, "disabled", siteState(t, controlDB, siteID))

	controlDB.SiteEffects.Upload = func(context.Context, string, s3utils.Retention, []string) error { return nil }
	require.NoError(t, controlDB.MoveSite(ctx, siteID, "archive", "alice"))
	assert.Equal(t, "archived", siteState(t, controlDB, siteID))
	require.NoError(t, controlDB.MoveSite(ctx, siteID, "restore", "bob"))
	assert.Equal(t, "live", siteState(t, controlDB, siteID))

	// Each change that the state machine allows is a workflow that ends, and its records say who asked and why
	start := "the start moved to asked, as the workflow started; "
	assert.ElementsMatch(t, []string{
		"done ended: " + start + "asked moved to disable, as the event disable; " +
			`disable moved to done, as the answer to "Is the site live?" is yes: by alice; sent disable (2.0)`,
		"failed ended: " + start + "asked moved to archive, as the event archive; " +
			`archive moved to archiving, as the answer to "Is the site disabled?" is yes: by alice; sent archive (2.0); ` +
			"archiving moved to failed, as the event archive_failed",
		"done ended: " + start + "asked moved to archive, as the event archive; " +
			`archive moved to archiving, as the answer to "Is the site disabled?" is yes: by alice; sent archive (2.0); ` +
			"archiving moved to done, as the event archived",
		"done ended: " + start + "asked moved to restore, as the event restore; " +
			`restore moved to restoring, as the answer to "Is the site archived?" is yes: by bob; sent restore (2.0); ` +
			"restoring moved to done, as the event restored",
	}, siteWorkflows(t, controlDB, siteID))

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

// The site's admin deletes their live site, which archives it, and an archive that fails leaves it live. A control
// admin archives only a disabled site, and the site's admin closes only a live site.
func TestSiteWorkflowClosesALiveSite(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, siteID := t.Context(), site.SiteDB.Subdomain
	assert.ErrorIs(t, controlDB.MoveSite(ctx, siteID, "archive", "alice"), statemachine.ErrNotAllowed, "a live site is not archived by control")
	controlDB.SiteEffects.Upload = func(context.Context, string, s3utils.Retention, []string) error { return errors.New("S3 is down") }
	require.Error(t, controlDB.MoveSite(ctx, siteID, "close", "site admin"))
	assert.Equal(t, "live", siteState(t, controlDB, siteID))

	controlDB.SiteEffects.Upload = func(context.Context, string, s3utils.Retention, []string) error { return nil }
	require.NoError(t, controlDB.MoveSite(ctx, siteID, "close", "site admin"))
	assert.Equal(t, "archived", siteState(t, controlDB, siteID))
	assert.ErrorIs(t, controlDB.MoveSite(ctx, siteID, "close", "site admin"), statemachine.ErrNotAllowed, "an archived site is not closed")
	assert.Contains(t, siteWorkflows(t, controlDB, siteID), "done ended: the start moved to asked, as the workflow started; "+
		"asked moved to close, as the event close; "+
		`close moved to archiving, as the answer to "Is the site live?" is yes: by site admin; sent archive (2.0); `+
		"archiving moved to done, as the event archived")
}

// A change starts in the state of the site's row, so a site disabled outside the workflow is enabled, and a change
// asked for while another is not done is refused
func TestSiteWorkflowStartsInTheStateOfTheRow(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, siteID := t.Context(), site.SiteDB.Subdomain
	_, err := controlDB.Queries.DisableSite(ctx, controldb.DisableSiteParams{ID: siteID})
	require.NoError(t, err)

	assert.ErrorIs(t, controlDB.MoveSite(ctx, siteID, "disable", "alice"), db.ErrSiteNotMoved)
	require.NoError(t, controlDB.MoveSite(ctx, siteID, "enable", "alice"))
	assert.Equal(t, "live", siteState(t, controlDB, siteID))

	// An archive that waits for its effect, as one sent by another server, keeps its workflow open
	m, err := sitelife.Machine()
	require.NoError(t, err)
	_, err = db.StartWorkflow(ctx, controlDB.Workflows, m, db.WorkflowOf{SiteID: siteID}, sitelife.Site{State: "live"}, 0)
	require.NoError(t, err)
	assert.ErrorIs(t, controlDB.MoveSite(ctx, siteID, "disable", "alice"), db.ErrSiteNotMoved)
	assert.Equal(t, "live", siteState(t, controlDB, siteID))
	assert.ErrorContains(t, controlDB.MoveSite(ctx, siteID, "archived", "alice"), `site: no change "archived"`)
}

// An effect sent again, as after a stop, does nothing to a row already in the state it makes, and a change of a row
// already changed is refused
func TestSiteWorkflowEffectsAreSentAgainSafely(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, siteID := t.Context(), site.SiteDB.Subdomain
	require.NoError(t, controlDB.MoveSite(ctx, siteID, "disable", "alice"))
	uploads := 0
	require.NoError(t, controlDB.ArchiveSite(ctx, siteID, func(context.Context, string, s3utils.Retention, []string) error { uploads++; return nil }))

	controlDB.SiteEffects.Upload = func(context.Context, string, s3utils.Retention, []string) error { uploads++; return nil }
	assert.ErrorIs(t, controlDB.MoveSite(ctx, siteID, "archive", "alice"), db.ErrSiteNotMoved, "an archived site is not archived again")
	assert.Equal(t, 1, uploads)
}

// A site never used is deleted, with its push credentials, whose tokens are forgotten. Its workflow ends, and is kept,
// though the site's other workflows are deleted with it. A deleted site has no change.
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
	assert.Equal(t, []string{"done ended: the start moved to asked, as the workflow started; asked moved to delete, as the event unused; " +
		`delete moved to deleting, as the answer to "Is the site live or disabled?" is yes: it was never used; sent delete (2.0); ` +
		"deleting moved to done, as the event deleted"}, siteWorkflows(t, controlDB, siteID))
	_, err = controlDB.Workflows.Queries.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: alarm})
	assert.Error(t, err, "the site's other workflows are deleted with it")

	assert.ErrorIs(t, controlDB.MoveSite(ctx, siteID, "enable", "alice"), db.ErrSiteNotMoved, "a deleted site has no change")
}
