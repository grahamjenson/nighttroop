package startup

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"
	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/background/backup_sites"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/replica"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/logsdb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/page"
	"nighttroop.t1d.nz/utils/s3utils"
	"nighttroop.t1d.nz/utils/testutils"
)

// The disaster recovery of docs/disaster_recovery.md, "The machine or its volume is lost": a server with S3 stops,
// its whole data folder is lost, and a server started on an empty one, with the same config, restores the control DB
// from its replica and each site from its own backup, with no step by a person. An archived site is restored from
// its archive in S3 after that. Only S3 (in memory here) carries anything from the first server to the second.
func TestALostVolumeIsRestoredFromS3(t *testing.T) {
	cfg, s3 := testutils.ReplicatedConfig(t)
	ctx := t.Context()
	noPage := func(_ context.Context, _ page.Level, message string, _ ...any) { t.Fatalf("paged: %s", message) }
	// start is the server's start, from the control DB's restore to its sites' restore in the background
	start := func() *db.ControlDB {
		control := replica.New(cfg, s3)
		require.NoError(t, restoreFromS3(ctx, cfg, control, noPage))
		require.NoError(t, restoreUnopened(ctx, cfg, control, noPage))
		controlDB, err := openControlDB(ctx, cfg, s3, control, noPage, &startSteps{})
		require.NoError(t, err)
		require.True(t, cfg.Status.S3Working, "S3 stays on")
		return controlDB
	}
	reading := func(controlDB *db.ControlDB, siteID string) float64 {
		site, _, err := controlDB.GetSite(ctx, siteID)
		require.NoError(t, err, siteID)
		row, err := site.Queries().GetGlucoseReading(ctx, sitedb.GetGlucoseReadingParams{ID: "kept"})
		require.NoError(t, err, siteID)
		return row.Mgdl
	}

	// The first server: a site written to, a new site never written to, and a site that is archived
	first := start()
	for siteID, mgdl := range map[string]float64{"lostsite": 120, "newsiteb": 0, "archsite": 95} {
		_, err := first.CreateSiteWithID(ctx, siteID)
		require.NoError(t, err)
		if mgdl == 0 {
			continue
		}
		// A reading of now, as the last backup packages a site, and deletes the rows of a day older than the hot days
		site, _, err := first.GetSite(ctx, siteID)
		require.NoError(t, err)
		_, err = site.Queries().CreateGlucoseReading(ctx, sitedb.CreateGlucoseReadingParams{ID: "kept", Mgdl: mgdl, ReadingType: "sgv", OccurredAt: time.Now().UnixMilli(), CreatedByIdentityName: "phone"})
		require.NoError(t, err)
		require.NoError(t, first.Queries.UpdateSiteDateFlags(ctx, controldb.UpdateSiteDateFlagsParams{LastWriteAt: new(time.Now().UnixMilli()), ID: siteID}))
	}
	_, err := first.Queries.DisableSite(ctx, controldb.DisableSiteParams{ID: "archsite"})
	require.NoError(t, err)
	require.NoError(t, first.ArchiveSite(ctx, "archsite", s3.UploadFilesToS3))
	identities, err := first.Queries.AllSiteIdentities(ctx, controldb.AllSiteIdentitiesParams{SiteID: "lostsite"})
	require.NoError(t, err)
	require.NotEmpty(t, identities)
	// It stops as shutdown stops it: a last backup of each site to S3, then the control DB's last writes to its replica
	backup_sites.SetupBackupSiteJob(first, cfg, s3).BackupToS3(ctx)
	require.NoError(t, first.Close())

	// The volume is lost: the next server has the same config and an empty data folder
	cfg.DataDir = t.TempDir()
	require.False(t, utils.FileExists(controldb.GetPath(cfg)))
	second := start()
	t.Cleanup(func() { second.Close() })
	require.FileExists(t, controldb.GetPath(cfg), "the control DB is restored from its replica")

	// The live sites are restored in the background, each from its own backup, and served again with their data
	require.Eventually(t, func() bool { return len(second.UnavailableSites()) == 0 }, 30*time.Second, 20*time.Millisecond,
		"every live site is restored from its backup in S3")
	require.Equal(t, float64(120), reading(second, "lostsite"))
	_, _, err = second.GetSite(ctx, "newsiteb")
	require.NoError(t, err, "a site never written to is restored too")
	// Each restore is an event the control admin sees, recorded just after the site is served again
	for _, siteID := range []string{"lostsite", "newsiteb"} {
		require.Eventually(t, func() bool {
			events, err := second.Logs.Queries.SearchEvents(ctx, logsdb.SearchEventsParams{SiteID: &siteID, Type: new("site_db_missing"), Limit: 10})
			return err == nil && len(events) == 1 && *events[0].Attributes == `{"restored":true}`
		}, 30*time.Second, 20*time.Millisecond, siteID)
	}

	// The control DB has its identities, so each person signs in as before, and its control admin
	restored, err := second.Queries.AllSiteIdentities(ctx, controldb.AllSiteIdentitiesParams{SiteID: "lostsite"})
	require.NoError(t, err)
	require.Equal(t, identities, restored)
	admins, err := second.Queries.CountControlAdmins(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 1, admins)
	require.Empty(t, second.SetupCode(), "the server is not in setup")

	// The archived site is still archived, and a control admin's Restore brings it back from its archive in S3
	row, err := second.Queries.GetSiteInAnyState(ctx, controldb.GetSiteInAnyStateParams{ID: "archsite"})
	require.NoError(t, err)
	require.Equal(t, "archived", row.State)
	require.NoError(t, second.HydrateSite(ctx, "archsite", s3.DownloadFilesFromS3))
	require.Equal(t, float64(95), reading(second, "archsite"))
}

// The disaster recovery of docs/disaster_recovery.md, "The S3 bucket is lost": every object of the bucket is deleted
// while the server's volume is good. After a restart the control DB replicates whole again, and a site written since
// is backed up again, so a later loss of the volume is recovered from the bucket.
func TestAnEmptiedBucketIsFilledAgainFromTheVolume(t *testing.T) {
	// As testutils.FakeS3, with its backend here, to delete its objects
	t.Setenv("AWS_CA_BUNDLE", "")
	cfg := *testutils.GetTestServerConfig()
	cfg.Mode, cfg.DataDir = consts.Development, t.TempDir()
	backend := s3mem.New()
	require.NoError(t, backend.CreateBucket(cfg.S3Bucket))
	bucket := httptest.NewServer(gofakes3.New(backend).Server())
	t.Cleanup(bucket.Close)
	cfg.S3URL, cfg.Status.S3Working = bucket.URL, true
	s3, ctx := s3utils.NewS3Client(&cfg), t.Context()
	noPage := func(_ context.Context, _ page.Level, message string, _ ...any) { t.Fatalf("paged: %s", message) }
	start := func() *db.ControlDB {
		control := replica.New(&cfg, s3)
		require.NoError(t, restoreFromS3(ctx, &cfg, control, noPage))
		controlDB, err := openControlDB(ctx, &cfg, s3, control, noPage, &startSteps{})
		require.NoError(t, err)
		require.True(t, cfg.Status.S3Working, "S3 stays on")
		return controlDB
	}
	stop := func(controlDB *db.ControlDB) {
		backup_sites.SetupBackupSiteJob(controlDB, &cfg, s3).BackupToS3(ctx)
		require.NoError(t, controlDB.Close())
	}
	written := func(controlDB *db.ControlDB, siteID string) {
		require.NoError(t, controlDB.Queries.UpdateSiteDateFlags(ctx, controldb.UpdateSiteDateFlagsParams{LastWriteAt: new(time.Now().UnixMilli()), ID: siteID}))
	}

	first := start()
	_, err := first.CreateSiteWithID(ctx, "bucketst")
	require.NoError(t, err)
	written(first, "bucketst")
	stop(first)
	require.NotEmpty(t, testutils.ControlReplicaFiles(t, &cfg, s3))

	// The bucket loses every object
	objects, err := backend.ListBucket(cfg.S3Bucket, nil, gofakes3.ListBucketPage{})
	require.NoError(t, err)
	keys := []string{}
	for _, object := range objects.Contents {
		keys = append(keys, object.Key)
	}
	_, err = backend.DeleteMulti(cfg.S3Bucket, keys...)
	require.NoError(t, err)
	require.Empty(t, testutils.ControlReplicaFiles(t, &cfg, s3))
	_, found, err := s3.DownloadFilesFromS3(ctx, sitedb.GetS3SitePath("bucketst", &cfg), t.TempDir())
	require.NoError(t, err)
	require.False(t, found, "the site's backup is gone")

	// The server restarts on its volume, a site is made and the first is written to, and it stops
	second := start()
	_, err = second.CreateSiteWithID(ctx, "aftersit")
	require.NoError(t, err)
	written(second, "bucketst")
	stop(second)

	// A server on an empty volume then restores both from the bucket
	cfg.DataDir = t.TempDir()
	third := start()
	t.Cleanup(func() { third.Close() })
	require.Eventually(t, func() bool { return len(third.UnavailableSites()) == 0 }, 30*time.Second, 20*time.Millisecond,
		"both sites are restored from the bucket")
	for _, siteID := range []string{"bucketst", "aftersit"} {
		_, _, err := third.GetSite(ctx, siteID)
		require.NoError(t, err, siteID)
	}
}
