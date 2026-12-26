package db_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pierrec/lz4/v4"
	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/logsdb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/s3utils"
	"github.com/grahamjenson/nighttroop/modules/statemachine"
	"nighttroop.t1d.nz/utils/testutils"
	"nighttroop.t1d.nz/utils/thin"
)

// Sites created at the same time must each get their own subdomain and site DB
func TestCreateSiteConcurrently(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)

	const count = 10
	subdomains := make([]string, count)
	errs := make([]error, count)
	var wg sync.WaitGroup
	for i := range count {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := controlDB.CreateSite(t.Context())
			errs[i] = err
			if err == nil {
				subdomains[i] = result.SiteDB.Subdomain
			}
		}()
	}
	wg.Wait()

	seen := map[string]bool{}
	for i := range count {
		require.NoError(t, errs[i])
		require.False(t, seen[subdomains[i]], "subdomain %s created twice", subdomains[i])
		seen[subdomains[i]] = true

		siteDB, _, err := controlDB.GetSite(t.Context(), subdomains[i])
		require.NoError(t, err, "site %s was not created", subdomains[i])
		_, err = siteDB.Queries().GetMostRecentProfileStore(t.Context())
		require.NoError(t, err, "site %s DB is not usable", subdomains[i])
	}
}

// A site DB that cannot be created is an error, not a panic
func TestCreateSiteWhenSiteDBFails(t *testing.T) {
	cfg, controlDB := testutils.NewControlDB(t)

	// A file where the data folder should be, so the site DB cannot be written
	badCfg := *cfg
	badCfg.Mode = consts.Development
	badCfg.DataDir = filepath.Join(t.TempDir(), "not-a-folder")
	require.NoError(t, os.WriteFile(badCfg.DataDir, nil, 0o600))
	controlDB.ServerConfig = &badCfg

	_, err := controlDB.CreateSite(t.Context())
	require.ErrorContains(t, err, "Site DB Creation Error")
}

func TestArchiveSite(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, siteID := t.Context(), site.SiteDB.Subdomain
	_, err := controlDB.Queries.DisableSite(ctx, controldb.DisableSiteParams{ID: siteID})
	require.NoError(t, err)

	// An upload that fails keeps the site
	require.Error(t, controlDB.ArchiveSite(ctx, siteID, func(context.Context, string, s3utils.Retention, []string) error { return errors.New("S3 is down") }))
	row, err := controlDB.Queries.GetSiteInAnyState(ctx, controldb.GetSiteInAnyStateParams{ID: siteID})
	require.NoError(t, err)
	require.Equal(t, "disabled", row.State)

	// The site's backup is uploaded to its archive path, then it is archived and closed here
	var uploadedKey string
	var uploadedRetention s3utils.Retention
	var uploadedPaths []string
	require.NoError(t, controlDB.ArchiveSite(ctx, siteID, func(_ context.Context, key string, retention s3utils.Retention, paths []string) error {
		uploadedKey, uploadedRetention, uploadedPaths = key, retention, paths
		return nil
	}))
	require.Equal(t, sitedb.GetS3ArchivePath(siteID, cfg), uploadedKey)
	require.Equal(t, s3utils.SiteRetention, uploadedRetention)
	require.Len(t, uploadedPaths, 1)
	require.Equal(t, filepath.Base(site.SiteDB.BackupPath), filepath.Base(uploadedPaths[0]))
	row, err = controlDB.Queries.GetSiteInAnyState(ctx, controldb.GetSiteInAnyStateParams{ID: siteID})
	require.NoError(t, err)
	require.Equal(t, "archived", row.State)
	require.NotNil(t, row.ArchivedAt)
	require.FileExists(t, site.SiteDB.BackupPath, "its archive is kept here, as its backup, to restore from first")

	// It is no longer open, so it cannot be archived again
	require.ErrorContains(t, controlDB.ArchiveSite(ctx, siteID, func(context.Context, string, s3utils.Retention, []string) error { return nil }), "is not open")
}

// A backup rewriting the site's backup file while it is archived does not change the archive uploaded
func TestArchiveSiteDuringBackup(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, siteID := t.Context(), site.SiteDB.Subdomain
	_, err := controlDB.Queries.DisableSite(ctx, controldb.DisableSiteParams{ID: siteID})
	require.NoError(t, err)

	var uploaded string
	require.NoError(t, controlDB.ArchiveSite(ctx, siteID, func(_ context.Context, _ string, _ s3utils.Retention, paths []string) error {
		require.NoError(t, utils.MkParentDirs(site.SiteDB.BackupPath))
		require.NoError(t, os.WriteFile(site.SiteDB.BackupPath, []byte("half written"), 0o600))
		file, err := os.Open(paths[0])
		require.NoError(t, err)
		defer file.Close()
		data, err := io.ReadAll(lz4.NewReader(file))
		require.NoError(t, err)
		uploaded = paths[0]
		require.True(t, strings.HasPrefix(string(data), "SQLite format 3\x00"), "the archive is a whole DB, compressed")
		return nil
	}))
	// Named as the site's DB so it hydrates, and kept here as its backup once uploaded, in place of the one the backup
	// rewrote
	require.Equal(t, filepath.Base(site.SiteDB.BackupPath), filepath.Base(uploaded))
	require.NoFileExists(t, uploaded)
	kept, err := os.Open(site.SiteDB.BackupPath)
	require.NoError(t, err)
	defer kept.Close()
	data, err := io.ReadAll(lz4.NewReader(kept))
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(string(data), "SQLite format 3\x00"))
}

// uploadWorks is an upload of a site's archive to S3 that works
func uploadWorks(context.Context, string, s3utils.Retention, []string) error { return nil }

// An archived site's archive is kept here too, and without S3 it hydrates from it with its data, migrated and live
// again; with S3 too, the archive here is used first, without a download
func TestArchiveAndHydrateHereWithoutS3(t *testing.T) {
	cfg, controlDB := testutils.NewControlDB(t)
	fileCfg := *cfg
	fileCfg.Mode, fileCfg.DataDir = consts.Development, t.TempDir()
	controlDB.ServerConfig = &fileCfg
	ctx := t.Context()
	site, err := controlDB.CreateSite(ctx)
	require.NoError(t, err)
	siteID := site.SiteDB.Subdomain
	_, err = site.SiteDB.Queries().CreateGlucoseReading(ctx, sitedb.CreateGlucoseReadingParams{ID: "kept", Mgdl: 120, ReadingType: "sgv", OccurredAt: 1, CreatedByIdentityName: "phone"})
	require.NoError(t, err)
	_, err = controlDB.Queries.DisableSite(ctx, controldb.DisableSiteParams{ID: siteID})
	require.NoError(t, err)

	require.NoError(t, controlDB.ArchiveSite(ctx, siteID, uploadWorks))
	require.NoFileExists(t, sitedb.GetPath(siteID, &fileCfg))
	require.FileExists(t, sitedb.GetBackupPath(siteID, &fileCfg))

	notCalled := func(context.Context, string, string) (int64, bool, error) {
		t.Fatal("the archive here is restored first, without a download")
		return 0, false, nil
	}
	require.NoError(t, controlDB.HydrateSite(ctx, siteID, notCalled))
	row, err := controlDB.Queries.GetSiteInAnyState(ctx, controldb.GetSiteInAnyStateParams{ID: siteID})
	require.NoError(t, err)
	require.Equal(t, "live", row.State)
	siteDB, _, err := controlDB.GetSite(ctx, siteID)
	require.NoError(t, err)
	reading, err := siteDB.Queries().GetGlucoseReading(ctx, sitedb.GetGlucoseReadingParams{ID: "kept"})
	require.NoError(t, err)
	require.Equal(t, 120.0, reading.Mgdl)

	// Archived again with no archive here and no S3, it cannot be hydrated, and stays archived
	_, err = controlDB.Queries.DisableSite(ctx, controldb.DisableSiteParams{ID: siteID})
	require.NoError(t, err)
	require.NoError(t, controlDB.ArchiveSite(ctx, siteID, uploadWorks))
	require.NoError(t, os.Remove(sitedb.GetBackupPath(siteID, &fileCfg)))
	require.ErrorContains(t, controlDB.HydrateSite(ctx, siteID, nil), "no archive here, and S3 is off")
	row, err = controlDB.Queries.GetSiteInAnyState(ctx, controldb.GetSiteInAnyStateParams{ID: siteID})
	require.NoError(t, err)
	require.Equal(t, "archived", row.State)
}

// An archive that does not open, as one archived long ago, still makes the site live, but unavailable with its DB kept
// here, so its page offers the fixes
func TestHydrateSiteThatDoesNotOpenIsUnavailable(t *testing.T) {
	cfg, controlDB := testutils.NewControlDB(t)
	fileCfg := *cfg
	fileCfg.Mode, fileCfg.DataDir = consts.Development, t.TempDir()
	controlDB.ServerConfig = &fileCfg
	ctx := t.Context()
	site, err := controlDB.CreateSite(ctx)
	require.NoError(t, err)
	siteID := site.SiteDB.Subdomain
	_, err = controlDB.Queries.DisableSite(ctx, controldb.DisableSiteParams{ID: siteID})
	require.NoError(t, err)
	require.NoError(t, controlDB.ArchiveSite(ctx, siteID, uploadWorks))

	// The archive here holds a file that is not a DB
	file, err := os.Create(sitedb.GetBackupPath(siteID, &fileCfg))
	require.NoError(t, err)
	writer := lz4.NewWriter(file)
	_, err = writer.Write([]byte("not a sqlite db, but long enough to have a header of one"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	require.NoError(t, file.Close())

	require.NoError(t, controlDB.HydrateSite(ctx, siteID, nil))
	row, err := controlDB.Queries.GetSiteInAnyState(ctx, controldb.GetSiteInAnyStateParams{ID: siteID})
	require.NoError(t, err)
	require.Equal(t, "live", row.State)
	require.Equal(t, "cannot_open", controlDB.UnavailableSites()[siteID])
	require.FileExists(t, sitedb.GetPath(siteID, &fileCfg))

	// A second restore, as of a request sent two times, is refused, and the DB kept for the fixes stays
	require.ErrorIs(t, controlDB.HydrateSite(ctx, siteID, nil), statemachine.ErrNotAllowed)
	require.FileExists(t, sitedb.GetPath(siteID, &fileCfg))
	require.Equal(t, "cannot_open", controlDB.UnavailableSites()[siteID])
}

// A backup here that does not decompress, as one cut short on a full disk, does not stop the restore while S3 has the
// archive: it is downloaded. Without S3 the restore is refused, and the site stays archived
func TestHydrateSiteDownloadsWhenItsBackupHereIsDamaged(t *testing.T) {
	cfg, controlDB := testutils.NewControlDB(t)
	fileCfg := *cfg
	fileCfg.Mode, fileCfg.DataDir = consts.Development, t.TempDir()
	controlDB.ServerConfig = &fileCfg
	ctx := t.Context()
	site, err := controlDB.CreateSite(ctx)
	require.NoError(t, err)
	siteID := site.SiteDB.Subdomain
	_, err = site.SiteDB.Queries().CreateGlucoseReading(ctx, sitedb.CreateGlucoseReadingParams{ID: "kept", Mgdl: 120, ReadingType: "sgv", OccurredAt: 1, CreatedByIdentityName: "phone"})
	require.NoError(t, err)
	_, err = controlDB.Queries.DisableSite(ctx, controldb.DisableSiteParams{ID: siteID})
	require.NoError(t, err)

	// S3 keeps the archive as it was uploaded, and the backup here is then damaged
	var archive []byte
	require.NoError(t, controlDB.ArchiveSite(ctx, siteID, func(_ context.Context, _ string, _ s3utils.Retention, paths []string) error {
		archive, err = os.ReadFile(paths[0])
		return err
	}))
	require.NoError(t, os.WriteFile(sitedb.GetBackupPath(siteID, &fileCfg), []byte("not lz4"), 0o600))

	require.ErrorContains(t, controlDB.HydrateSite(ctx, siteID, nil), "from its backup here")
	row, err := controlDB.Queries.GetSiteInAnyState(ctx, controldb.GetSiteInAnyStateParams{ID: siteID})
	require.NoError(t, err)
	require.Equal(t, "archived", row.State)

	download := func(_ context.Context, _ string, outpath string) (int64, bool, error) {
		data, err := io.ReadAll(lz4.NewReader(bytes.NewReader(archive)))
		require.NoError(t, err)
		return int64(len(data)), true, os.WriteFile(filepath.Join(outpath, siteID+".sqlite"), data, 0o600)
	}
	require.NoError(t, controlDB.HydrateSite(ctx, siteID, download))
	require.Empty(t, controlDB.UnavailableSites()[siteID])
	siteDB, _, err := controlDB.GetSite(ctx, siteID)
	require.NoError(t, err)
	reading, err := siteDB.Queries().GetGlucoseReading(ctx, sitedb.GetGlucoseReadingParams{ID: "kept"})
	require.NoError(t, err)
	require.Equal(t, 120.0, reading.Mgdl)
}

// An archived site hydrates from its archive with its data, live again and open, and only an archived one does
func TestHydrateSite(t *testing.T) {
	cfg, controlDB := testutils.NewControlDB(t)
	// Site DBs in files, so the archive holds the site's data
	fileCfg := *cfg
	fileCfg.Mode = consts.Development
	fileCfg.DataDir = t.TempDir()
	controlDB.ServerConfig = &fileCfg
	ctx := t.Context()
	site, err := controlDB.CreateSite(ctx)
	require.NoError(t, err)
	siteID := site.SiteDB.Subdomain
	_, err = site.SiteDB.Queries().CreateGlucoseReading(ctx, sitedb.CreateGlucoseReadingParams{ID: "kept", Mgdl: 120, ReadingType: "sgv", OccurredAt: 1, CreatedByIdentityName: "phone"})
	require.NoError(t, err)

	// A stand in for S3, holding the archive's compressed file, and decompressing it as a download does
	archive := filepath.Join(t.TempDir(), siteID+".sqlite.lz4")
	download := func(_ context.Context, key string, outpath string) (int64, bool, error) {
		require.Equal(t, sitedb.GetS3ArchivePath(siteID, &fileCfg), key)
		file, err := os.Open(archive)
		if errors.Is(err, os.ErrNotExist) {
			return 0, false, nil
		}
		require.NoError(t, err)
		defer file.Close()
		data, err := io.ReadAll(lz4.NewReader(file))
		require.NoError(t, err)
		return int64(len(data)), true, os.WriteFile(filepath.Join(outpath, siteID+".sqlite"), data, 0o600)
	}

	// A live site, open here, is not hydrated
	require.ErrorContains(t, controlDB.HydrateSite(ctx, siteID, download), "already open")

	require.NoError(t, controlDB.Queries.UpdateSitesBackupUploaded(ctx, controldb.UpdateSitesBackupUploadedParams{IDs: []string{siteID}}))
	_, err = controlDB.Queries.DisableSite(ctx, controldb.DisableSiteParams{ID: siteID})
	require.NoError(t, err)
	require.NoError(t, controlDB.ArchiveSite(ctx, siteID, func(_ context.Context, _ string, _ s3utils.Retention, paths []string) error {
		data, err := os.ReadFile(paths[0])
		require.NoError(t, err)
		return os.WriteFile(archive, data, 0o600)
	}))
	require.NoFileExists(t, sitedb.GetPath(siteID, &fileCfg))
	// The archive kept here goes, as on a new server, so it is downloaded from S3
	require.NoError(t, os.Remove(sitedb.GetBackupPath(siteID, &fileCfg)))

	// A download that fails, or finds no archive, leaves it archived
	require.Error(t, controlDB.HydrateSite(ctx, siteID, func(context.Context, string, string) (int64, bool, error) { return 0, false, errors.New("S3 is down") }))
	require.ErrorContains(t, controlDB.HydrateSite(ctx, siteID, func(context.Context, string, string) (int64, bool, error) { return 0, false, nil }), "has no archive")
	row, err := controlDB.Queries.GetSiteInAnyState(ctx, controldb.GetSiteInAnyStateParams{ID: siteID})
	require.NoError(t, err)
	require.Equal(t, "archived", row.State)

	// Hydrated, it is live and open with its data, as if just used so it is not disabled again straight away
	require.NoError(t, controlDB.HydrateSite(ctx, siteID, download))
	row, err = controlDB.Queries.GetSiteInAnyState(ctx, controldb.GetSiteInAnyStateParams{ID: siteID})
	require.NoError(t, err)
	require.Equal(t, "live", row.State)
	require.Nil(t, row.ArchivedAt)
	// Its backup left it out while it was archived, so it is to be uploaded again soon
	require.Nil(t, row.BackupUploadedAt)
	require.Nil(t, row.DisabledAt)
	require.NotNil(t, row.LastSeenAt)
	require.InDelta(t, time.Now().UnixMilli(), *row.LastSeenAt, 60_000)
	siteDB, _, err := controlDB.GetSite(ctx, siteID)
	require.NoError(t, err)
	reading, err := siteDB.Queries().GetGlucoseReading(ctx, sitedb.GetGlucoseReadingParams{ID: "kept"})
	require.NoError(t, err)
	require.Equal(t, 120.0, reading.Mgdl)
}

// A loop's status is kept whole for a day, as followers read a day of them; then only its predictions and AAPS's
// console log are cleared, keeping the rest as sent and its updated_at: for every open site every 10 minutes, and for
// one site when it is thinned
func TestThinningClearsOldLoopStatuses(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, q := t.Context(), site.SiteDB.Queries()
	aaps := `{"iob":{"iob":1.2},"suggested":{"bg":110,"COB":20,"reason":"COB 20","predBGs":{"IOB":[120,118]},"consoleLog":["Autosens ratio: 1.2; "],"consoleError":["CR:10"]},
		"enacted":{"rate":1,"predBGs":{"ZT":[120]},"consoleLog":["target_bg from 100 to 92; "],"consoleError":[]}}`
	aapsCleared := `{"iob":{"iob":1.2},"suggested":{"bg":110,"COB":20,"reason":"COB 20"},"enacted":{"rate":1}}`
	loop := `{"name":"Loop","iob":{"iob":3},"cob":{"cob":12},"recommendedBolus":0.1,"predicted":{"startDate":"2024-01-01T00:05:00Z","values":[120,130]}}`
	loopCleared := `{"name":"Loop","iob":{"iob":3},"cob":{"cob":12},"recommendedBolus":0.1,"predicted":{"startDate":"2024-01-01T00:05:00Z"}}`
	createAt := func(id, device string, status *string, occurredAt time.Time) {
		_, err := q.CreateDeviceReport(ctx, sitedb.CreateDeviceReportParams{ID: id, LoopStatusJson: status, LoopIob: new(1.2),
			OccurredAt: occurredAt.UnixMilli(), CreatedByDeviceName: &device, CreatedByIdentityName: "phone"})
		require.NoError(t, err)
	}
	create := func(id, device string, status *string, minutesAgo int) {
		createAt(id, device, status, time.Now().Add(-time.Duration(minutesAgo)*time.Minute))
	}
	statuses := map[string][2]string{"aaps": {aaps, aapsCleared}, "loop": {loop, loopCleared}}
	for device, status := range statuses {
		create(device+"-old", device, &status[0], 25*60)
		create(device+"-recent", device, &status[0], 10)
		create(device+"-newest", device, &status[0], 5)
	}
	// A newer report of AAPS's phone without a loop status, as a pump's own, does not change which are cleared
	create("aaps-pump-only", "aaps", nil, 1)
	// A device that stopped two days ago keeps its last day whole
	create("stopped-old", "stopped", &loop, 80*60)
	// A status whose predictions an earlier release cleared, with its console log kept
	onlyLog := `{"iob":{"iob":1.2},"suggested":{"bg":110,"consoleError":["CR:10"]}}`
	create("aaps-only-log", "aaps", &onlyLog, 26*60)
	create("stopped-last-day", "stopped", &loop, 60*60)
	create("stopped-newest", "stopped", &loop, 50*60)
	report := func(id string) *sitedb.DeviceReport {
		report, err := q.GetDeviceReport(ctx, sitedb.GetDeviceReportParams{ID: id})
		require.NoError(t, err)
		return report
	}
	updatedAt := report("aaps-old").UpdatedAt

	require.NoError(t, controlDB.PackageSites(ctx, controlDB.AllSites(), nil))
	for device, status := range statuses {
		require.JSONEq(t, status[1], *report(device + "-old").LoopStatusJson, "%s's status over a day old has no predictions", device)
		require.Equal(t, new(1.2), report(device+"-old").LoopIob, "%s's IOB extracted from it is kept", device)
		require.JSONEq(t, status[0], *report(device + "-recent").LoopStatusJson, "%s's status under a day old is kept whole", device)
		require.JSONEq(t, status[0], *report(device + "-newest").LoopStatusJson, "%s's newest is kept whole", device)
	}
	require.Equal(t, updatedAt, report("aaps-old").UpdatedAt, "clients syncing by srvModified do not fetch it again")
	require.JSONEq(t, `{"iob":{"iob":1.2},"suggested":{"bg":110}}`, *report("aaps-only-log").LoopStatusJson)
	require.JSONEq(t, loopCleared, *report("stopped-old").LoopStatusJson)
	require.JSONEq(t, loop, *report("stopped-last-day").LoopStatusJson, "a day before its device's newest is kept whole")
	require.JSONEq(t, loop, *report("stopped-newest").LoopStatusJson)

	// The job looks only at reports written in the last day, and those that turned a day old since then
	create("aaps-written-before", "aaps", &aaps, 26*60)
	require.NoError(t, db.ThinSiteSince(ctx, site.SiteDB, time.Now().Add(time.Hour).UnixMilli()))
	require.JSONEq(t, aaps, *report("aaps-written-before").LoopStatusJson, "a report written before since is not looked at")
	start := time.Now()
	createAt("turning-newest", "turning", &aaps, start.Add(time.Second))
	createAt("turning-old", "turning", &aaps, start.Add(-24*time.Hour+200*time.Millisecond))
	since := time.Now().Add(time.Millisecond)
	time.Sleep(time.Until(start.Add(400 * time.Millisecond)))
	require.NoError(t, db.ThinSiteSince(ctx, site.SiteDB, since.UnixMilli()))
	require.JSONEq(t, aapsCleared, *report("turning-old").LoopStatusJson, "a report written before since that turned a day old since is cleared")

	// Thinning the site looks at them all
	// An in-memory DB has no size to record
	sizeKB, err := controlDB.PackageSite(ctx, site.SiteDB.Subdomain)
	require.NoError(t, err)
	require.Nil(t, sizeKB)
	require.JSONEq(t, aapsCleared, *report("aaps-written-before").LoopStatusJson)
	require.JSONEq(t, aaps, *report("aaps-newest").LoopStatusJson)

	_, err = controlDB.PackageSite(ctx, "not-a-site")
	require.ErrorContains(t, err, "is not open")
}

// A pump as sent is kept only on its device's newest report with one; the others' are cleared,
// keeping their pump's battery and reservoir columns
func TestThinningClearsOldPumps(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, q := t.Context(), site.SiteDB.Queries()
	pump := `{"battery":{"percent":60},"reservoir":100,"extended":{"ActiveProfile":"Default"}}`
	create := func(id string, pump *string, minutesAgo int) {
		_, err := q.CreateDeviceReport(ctx, sitedb.CreateDeviceReportParams{ID: id, PumpJson: pump, PumpBatteryPercent: new(60.0),
			OccurredAt: time.Now().Add(-time.Duration(minutesAgo) * time.Minute).UnixMilli(), CreatedByDeviceName: new("aaps"), CreatedByIdentityName: "phone"})
		require.NoError(t, err)
	}
	create("old", &pump, 10)
	create("newest", &pump, 5)
	// A newer report without a pump, as the loop's alone, leaves the one before it the newest
	create("loop-only", nil, 1)
	report := func(id string) *sitedb.DeviceReport {
		report, err := q.GetDeviceReport(ctx, sitedb.GetDeviceReportParams{ID: id})
		require.NoError(t, err)
		return report
	}

	require.NoError(t, controlDB.PackageSites(ctx, controlDB.AllSites(), nil))
	require.Nil(t, report("old").PumpJson, "an older pump is cleared")
	require.Equal(t, new(60.0), report("old").PumpBatteryPercent, "its battery extracted from it is kept")
	require.JSONEq(t, pump, *report("newest").PumpJson, "the newest with a pump is kept")
}

// Thinning a site deletes the loop settings no profile or device report refers to any more, such as a deleted
// profile's, but each app's last seen, and keeps those one does
func TestThinningDeletesUnreferencedLoopSettings(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, q := t.Context(), site.SiteDB.Queries()
	ids := map[string]string{}
	upsert := func(name, app string, seenAt int64) {
		ids[name] = fmt.Sprintf("%064x", len(ids)+1)
		require.NoError(t, q.UpsertLoopSettings(ctx, sitedb.UpsertLoopSettingsParams{ID: ids[name], App: app, Source: "profile", SettingsJson: `{"maximumBolus":10}`, SeenAt: seenAt}))
	}
	for _, name := range []string{"loop", "remote", "configuration", "deleted-profile", "unreferenced"} {
		upsert(name, "loop", 1)
	}
	upsert("loop-newest", "loop", 2)
	upsert("aaps-older", "aaps", 1)
	upsert("aaps-newest", "aaps", 2)
	profile := func(id, loopSettingsID string, remoteSettingsID *string) {
		_, err := q.CreateProfilePreset(ctx, sitedb.CreateProfilePresetParams{ID: id, Name: "Default", ProfileStoreID: id, LoopSettingsID: &loopSettingsID,
			RemoteSettingsID: remoteSettingsID, OccurredAt: 1, CreatedByIdentityName: "phone"})
		require.NoError(t, err)
	}
	profile("kept", ids["loop"], new(ids["remote"]))
	profile("deleted", ids["deleted-profile"], nil)
	_, err := q.HardDeleteProfilePreset(ctx, sitedb.HardDeleteProfilePresetParams{ID: "deleted"})
	require.NoError(t, err)
	_, err = q.CreateDeviceReport(ctx, sitedb.CreateDeviceReportParams{ID: "report", ConfigurationID: new(ids["configuration"]), OccurredAt: time.Now().UnixMilli(), CreatedByIdentityName: "phone"})
	require.NoError(t, err)
	kept := func(name string) bool {
		_, err := q.GetLoopSettings(ctx, sitedb.GetLoopSettingsParams{ID: ids[name]})
		if errors.Is(err, sql.ErrNoRows) {
			return false
		}
		require.NoError(t, err)
		return true
	}

	// The site job, as before each backup, deletes them
	require.NoError(t, controlDB.PackageSites(ctx, controlDB.AllSites(), nil))
	for _, name := range []string{"loop", "remote", "configuration", "loop-newest", "aaps-newest"} {
		require.True(t, kept(name), "%s's settings are kept", name)
	}
	for _, name := range []string{"deleted-profile", "unreferenced", "aaps-older"} {
		require.False(t, kept(name), "%s's settings, which no record refers to, are deleted", name)
	}
}

// deviceReportsFixture makes device reports and says which of them thinning keeps
type deviceReportsFixture struct {
	t       *testing.T
	q       *sitedb.Queries
	reports map[string]deviceReportMade
}

type deviceReportMade struct {
	device     string
	occurredAt int64
	deleted    bool
}

// every makes a report of device every minute, as AAPS sends them, from 2½ minutes past from ago for hours, so none
// is on the edge of the last hour or of a week
func (f *deviceReportsFixture) every(device string, from, hours time.Duration, now time.Time) {
	for ago := from + 2*time.Minute + 30*time.Second; ago < from+hours; ago += time.Minute {
		id := fmt.Sprintf("%s-%d", device, ago/time.Minute)
		occurredAt := now.Add(-ago).UnixMilli()
		_, err := f.q.CreateDeviceReport(f.t.Context(), sitedb.CreateDeviceReportParams{ID: id, OccurredAt: occurredAt, CreatedByDeviceName: &device, CreatedByIdentityName: "phone"})
		require.NoError(f.t, err)
		f.reports[id] = deviceReportMade{device: device, occurredAt: occurredAt}
	}
}

func (f *deviceReportsFixture) delete(id string) {
	_, err := f.q.SoftDeleteDeviceReport(f.t.Context(), sitedb.SoftDeleteDeviceReportParams{ID: id, UpdatedByIdentityName: new("phone")})
	require.NoError(f.t, err)
	report := f.reports[id]
	report.deleted = true
	f.reports[id] = report
}

// kept is whether thinning at now keeps a report: one of the last hour, deleted, or not thinned, is kept, as is the
// newest of its device's not deleted in its bucket of 5 minutes, until a week old
func (f *deviceReportsFixture) kept(id string, now time.Time, thinned func(deviceReportMade) bool) bool {
	report := f.reports[id]
	bucket := thin.Bucket(report.occurredAt, now.UnixMilli())
	if bucket == 0 || report.deleted || !thinned(report) {
		return true
	}
	for _, other := range f.reports {
		if other.device == report.device && !other.deleted && other.occurredAt > report.occurredAt && other.occurredAt/bucket == report.occurredAt/bucket {
			return false
		}
	}
	return true
}

// remaining is each report left, deleted or not
func (f *deviceReportsFixture) remaining() map[string]bool {
	left, err := f.q.AllDeviceReports(f.t.Context(), sitedb.AllDeviceReportsParams{IncludeDeleted: true, Limit: 10_000})
	require.NoError(f.t, err)
	remaining := map[string]bool{}
	for _, report := range left {
		remaining[report.ID] = true
	}
	return remaining
}

// A device's reports are all kept for the last hour, then the newest in every 5 minutes until a week old, when all
// are deleted. It keeps its newest however old, until a week. A deleted report is neither removed, until a week, nor
// kept in another's place.
func TestThinningOldDeviceReports(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	f := &deviceReportsFixture{t: t, q: site.SiteDB.Queries(), reports: map[string]deviceReportMade{}}
	now, day := time.Now(), 24*time.Hour
	// A loop reporting every minute for 3 hours now, 3 days ago, and either side of a week old
	for _, from := range []time.Duration{0, 3 * day, 7*day - 90*time.Minute} {
		f.every("aaps", from, 3*time.Hour, now)
	}
	f.every("pump", 4*time.Hour, 3*time.Minute, now) // a pump that last reported 4 hours ago
	f.every("phone", 8*day, 3*time.Minute, now)      // a phone that last reported 8 days ago
	f.delete("aaps-102")
	f.delete(fmt.Sprintf("aaps-%d", (3*day+time.Hour)/time.Minute+2))
	f.delete(fmt.Sprintf("aaps-%d", (7*day+time.Hour)/time.Minute+2))

	require.NoError(t, controlDB.PackageSites(t.Context(), controlDB.AllSites(), nil))
	remaining := f.remaining()
	removed := 0
	for id, report := range f.reports {
		age := time.Duration(now.UnixMilli()-report.occurredAt) * time.Millisecond
		kept := age < 7*day && f.kept(id, now, func(deviceReportMade) bool { return true })
		require.Equal(t, kept, remaining[id], id)
		if !remaining[id] {
			removed++
		}
	}
	require.Greater(t, removed, 40, "most reports from before the last hour are removed")
	require.True(t, remaining["pump-242"] && remaining["aaps-2"] && remaining["aaps-57"] && remaining["aaps-102"])
	require.False(t, remaining[fmt.Sprintf("phone-%d", (8*day)/time.Minute+2)], "a device's newest report goes once a week old")
}

func TestNewControlDBOpensEverySite(t *testing.T) {
	cfg := *testutils.GetTestServerConfig()
	cfg.Mode = consts.Development // DBs in files, so they are there to open again
	cfg.DataDir = t.TempDir()
	ctx := context.Background()

	controlDB, err := db.NewControlDB(ctx, &cfg)
	require.NoError(t, err)
	subdomains := []string{}
	for range 10 {
		site, err := controlDB.CreateSite(ctx)
		require.NoError(t, err)
		subdomains = append(subdomains, site.SiteDB.Subdomain)
	}
	require.NoError(t, controlDB.Close())

	controlDB, err = db.NewControlDB(ctx, &cfg)
	require.NoError(t, err)
	require.Equal(t, 10, controlDB.GetNSitesDBs())
	for _, subdomain := range subdomains {
		site, _, err := controlDB.GetSite(ctx, subdomain)
		require.NoError(t, err)
		_, err = site.Queries().GetMostRecentProfileStore(ctx)
		require.NoError(t, err)
	}
	require.NoError(t, controlDB.Close())
}

// A site whose identities cannot be made is not kept, so no live site is left without its DB
func TestCreateSiteWhenIdentitiesFail(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	ctx, siteID := t.Context(), "failsite"
	// The site's second identity fails, after the site and its admin are written
	db.FailSiteIdentitiesAfterAdmin(t)

	_, err := controlDB.CreateSiteWithID(ctx, siteID)
	require.ErrorContains(t, err, "cannot create admin identity")
	_, err = controlDB.Queries.GetSiteInAnyState(ctx, controldb.GetSiteInAnyStateParams{ID: siteID})
	require.ErrorIs(t, err, sql.ErrNoRows, "the site is not kept")
	_, err = controlDB.Queries.GetSiteIdentity(ctx, controldb.GetSiteIdentityParams{SiteID: siteID, Name: consts.FIRST_ADMIN_NAME})
	require.ErrorIs(t, err, sql.ErrNoRows, "the site's admin is not kept")
}

// A live site whose DB file is missing, such as one restored before it was backed up, is unavailable and left out of the
// sites to back up, while the rest are opened
func TestStartWhenSiteDBIsMissing(t *testing.T) {
	cfg := *testutils.GetTestServerConfig()
	cfg.Mode = consts.Development
	cfg.DataDir = t.TempDir()
	ctx := t.Context()
	controlDB, err := db.NewControlDB(ctx, &cfg)
	require.NoError(t, err)
	for _, siteID := range []string{"keptsite", "kostsite"} {
		_, err := controlDB.CreateSiteWithID(ctx, siteID)
		require.NoError(t, err)
	}
	require.NoError(t, controlDB.Close())
	require.NoError(t, os.Remove(sitedb.GetPath("kostsite", &cfg)))

	controlDB, err = db.NewControlDB(ctx, &cfg)
	require.NoError(t, err, "the server starts")
	t.Cleanup(func() { controlDB.Close() })
	_, _, err = controlDB.GetSite(ctx, "keptsite")
	require.NoError(t, err)
	_, _, err = controlDB.GetSite(ctx, "kostsite")
	require.ErrorIs(t, err, db.ErrSiteUnavailable)

	sites, err := controlDB.Queries.GetLiveAndDisabledSites(ctx)
	require.NoError(t, err)
	require.Len(t, sites, 2)
	open := controlDB.GetSiteDBsFromModels(sites)
	require.Len(t, open, 1)
	require.Equal(t, "keptsite", open[0].Subdomain)
}

// A live site whose DB file is missing at start is unavailable, then restored, with its data, from its own backup; one
// with no backup stays unavailable while the server runs without it, and each is a site_db_missing event the control
// admin sees
func TestRestoreUnavailableSites(t *testing.T) {
	cfg := *testutils.GetTestServerConfig()
	cfg.Mode = consts.Development
	cfg.DataDir = t.TempDir()
	cfg.Status.S3Working = true
	ctx := t.Context()
	controlDB, err := db.NewControlDB(ctx, &cfg)
	require.NoError(t, err)
	for _, siteID := range []string{"keptsite", "kostsite", "kingsite"} {
		_, err := controlDB.CreateSiteWithID(ctx, siteID)
		require.NoError(t, err)
	}
	site, _, err := controlDB.GetSite(ctx, "kostsite")
	require.NoError(t, err)
	_, err = site.Queries().CreateGlucoseReading(ctx, sitedb.CreateGlucoseReadingParams{ID: "kept", Mgdl: 120, ReadingType: "sgv", OccurredAt: 1, CreatedByIdentityName: "phone"})
	require.NoError(t, err)
	require.NoError(t, controlDB.Close())

	// A stand in for S3 has kostsite's backup but not kingsite's
	backup := filepath.Join(t.TempDir(), "kostsite.sqlite")
	require.NoError(t, os.Rename(sitedb.GetPath("kostsite", &cfg), backup))
	require.NoError(t, os.Remove(sitedb.GetPath("kingsite", &cfg)))
	downloads, downloading := []string{}, sync.Mutex{} // the start restores many sites at one time
	// Like s3utils.DownloadFilesFromS3 it makes its staging folder beside outpath, and it leaves it there, as a start
	// killed part way through the download does
	download := func(_ context.Context, key string, outpath string) (int64, bool, error) {
		downloading.Lock()
		downloads = append(downloads, key)
		downloading.Unlock()
		if key != sitedb.GetS3SitePath("kostsite", &cfg) {
			return 0, false, nil
		}
		_, err := os.MkdirTemp(filepath.Dir(outpath), "."+filepath.Base(outpath)+"-restore-")
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(outpath, 0o755))
		data, err := os.ReadFile(backup)
		require.NoError(t, err)
		return int64(len(data)), true, os.WriteFile(filepath.Join(outpath, "kostsite.sqlite"), data, 0o600)
	}

	controlDB, err = db.NewControlDB(ctx, &cfg)
	require.NoError(t, err, "the start goes on without the missing sites")
	t.Cleanup(func() { controlDB.Close() })
	require.Equal(t, map[string]string{"kostsite": db.UnavailableMissing, "kingsite": db.UnavailableMissing}, controlDB.UnavailableSites())
	_, _, err = controlDB.GetSite(ctx, "kostsite")
	require.ErrorIs(t, err, db.ErrSiteUnavailable, "until it is restored")
	controlDB.RestoreUnavailableSites(ctx, download)
	require.Equal(t, map[string]string{"kingsite": db.UnavailableMissing}, controlDB.UnavailableSites(), "kingsite is not in the backup")
	require.ElementsMatch(t, []string{sitedb.GetS3SitePath("kostsite", &cfg), sitedb.GetS3SitePath("kingsite", &cfg)}, downloads,
		"each site is downloaded by itself")

	site, _, err = controlDB.GetSite(ctx, "kostsite")
	require.NoError(t, err, "the site is restored and open")
	reading, err := site.Queries().GetGlucoseReading(ctx, sitedb.GetGlucoseReadingParams{ID: "kept"})
	require.NoError(t, err)
	require.Equal(t, float64(120), reading.Mgdl)
	_, _, err = controlDB.GetSite(ctx, "kingsite")
	require.ErrorIs(t, err, db.ErrSiteUnavailable)
	entries, err := os.ReadDir(filepath.Dir(sitedb.GetSitesFolder("k", &cfg)))
	require.NoError(t, err)
	for _, entry := range entries {
		require.False(t, strings.HasPrefix(entry.Name(), "."), "no staging folder is left behind")
	}

	for siteID, attributes := range map[string]string{"kostsite": `{"restored":true}`, "kingsite": `{"restored":false,"reason":"not_in_backup"}`, "keptsite": ""} {
		found, err := controlDB.Logs.Queries.SearchEvents(ctx, logsdb.SearchEventsParams{SiteID: &siteID, Type: new("site_db_missing"), Limit: 10})
		require.NoError(t, err)
		if attributes == "" {
			require.Empty(t, found, siteID)
			continue
		}
		require.Len(t, found, 1, siteID)
		require.JSONEq(t, attributes, *found[0].Attributes, siteID)
	}
}

// A live site whose DB file is missing at start is unavailable, then restored from its backup, unless there is no S3
// or the restored DB cannot be opened, as when its migration fails, when it stays unavailable and the restored DB goes.
// The control admin sees each as a site_db_missing event.
func TestRestoreUnavailableSite(t *testing.T) {
	tests := []struct {
		name      string
		s3Working bool
		// dirty is a backup dirty at a migration it already has, so migrating it again fails, as one that keeps failing does
		dirty bool
		// restored is whether the site is restored and open
		restored bool
		event    string
	}{
		{name: "restored", s3Working: true, restored: true, event: `{"restored":true}`},
		{name: "without S3 it stays unavailable", event: `{"restored":false,"reason":"s3_not_working"}`},
		{name: "restored but its migration fails, it stays unavailable, as its migration failed", s3Working: true, dirty: true,
			event: `{"restored":false,"reason":"migration_failed"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := *testutils.GetTestServerConfig()
			cfg.Mode, cfg.DataDir, cfg.Status.S3Working = consts.Development, t.TempDir(), tt.s3Working
			ctx, siteID := t.Context(), "kostsite"
			controlDB, err := db.NewControlDB(ctx, &cfg)
			require.NoError(t, err)
			_, err = controlDB.CreateSiteWithID(ctx, siteID)
			require.NoError(t, err)
			require.NoError(t, controlDB.Close())

			// The site's backup, in a stand in for S3
			backup := filepath.Join(t.TempDir(), siteID+".sqlite")
			require.NoError(t, os.Rename(sitedb.GetPath(siteID, &cfg), backup))
			if tt.dirty {
				raw, err := sql.Open("sqlite", backup)
				require.NoError(t, err)
				_, err = raw.Exec("UPDATE schema_migrations SET dirty = 1")
				require.NoError(t, err)
				require.NoError(t, raw.Close())
			}
			download := func(_ context.Context, _ string, outpath string) (int64, bool, error) {
				require.NoError(t, os.MkdirAll(outpath, 0o755))
				data, err := os.ReadFile(backup)
				require.NoError(t, err)
				return int64(len(data)), true, os.WriteFile(filepath.Join(outpath, siteID+".sqlite"), data, 0o600)
			}

			controlDB, err = db.NewControlDB(ctx, &cfg)
			require.NoError(t, err)
			t.Cleanup(func() { controlDB.Close() })
			controlDB.RestoreUnavailableSites(ctx, download)
			_, _, openErr := controlDB.GetSite(ctx, siteID)
			if tt.restored {
				require.NoError(t, openErr, "the site is restored and open")
				require.Empty(t, controlDB.UnavailableSites())
			} else {
				require.ErrorIs(t, openErr, db.ErrSiteUnavailable)
				require.False(t, utils.FileExists(sitedb.GetPath(siteID, &cfg)), "a restored DB that does not open goes")
				if tt.dirty {
					require.Equal(t, map[string]string{siteID: db.UnavailableMigrationFailed}, controlDB.UnavailableSites())
				}
			}
			found, err := controlDB.Logs.Queries.SearchEvents(ctx, logsdb.SearchEventsParams{SiteID: &siteID, Type: new("site_db_missing"), Limit: 10})
			require.NoError(t, err)
			require.Len(t, found, 1)
			require.JSONEq(t, tt.event, *found[0].Attributes)
		})
	}
}
