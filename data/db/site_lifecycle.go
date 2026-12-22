package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sync/errgroup"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils"
	"nighttroop.t1d.nz/utils/aslog"
	"nighttroop.t1d.nz/utils/backup"
	"nighttroop.t1d.nz/utils/s3utils"
	"nighttroop.t1d.nz/utils/sitelife"

	"nighttroop.t1d.nz/utils/security"
)

// The life of a site in the control DB: create, delete, archive, restore from an archive (HydrateSite), and restore an
// unavailable site's DB from its backup at start.

// restoreParallelism is how many unavailable sites are restored at once, as a new server restores every site
const restoreParallelism = 16

// RestoreUnavailableSites restores each unavailable site from its latest backup, downloaded with download, a few at
// once, and opens it. Each is a site_db_missing event, and one not restored is logged as an error, so the control admin
// sees it. One not restored stays unavailable while the server runs without it.
func (db *ControlDB) RestoreUnavailableSites(ctx context.Context, download s3utils.DownloadFunc) {
	g := errgroup.Group{}
	g.SetLimit(restoreParallelism)
	for siteID := range db.UnavailableSites() {
		g.Go(func() error {
			// A server stopping before every site is restored leaves the rest to its next start
			if ctx.Err() != nil {
				return nil
			}
			// One whose DB is being made again now, or was already, is left to that
			if !db.unavailable.claim(siteID) {
				return nil
			}
			defer db.unavailable.release(siteID)
			siteCtx := aslog.WithSite(ctx, siteID)
			// Without S3 there is nothing to download, so it does not wait on a download that cannot work
			reason := ""
			if !db.ServerConfig.Status.S3Working {
				reason = "s3_not_working"
			} else if found, err := db.restoreSite(siteCtx, siteID, download); err != nil {
				slog.ErrorContext(siteCtx, "Cannot restore an unavailable site's DB from its backup", "site_id", siteID, "error", err)
				reason = "restore_failed"
				// A backup that cannot be migrated, as one from long ago, or whose schema is not the migrations', says so
				if why := unavailableReason(err); why != UnavailableCannotOpen {
					reason = why
					db.MakeSiteUnavailableFor(siteID, err)
				}
			} else if !found {
				reason = "not_in_backup"
			}
			if reason == "" {
				db.unavailable.opened(siteID, "restore")
				slog.InfoContext(siteCtx, "Unavailable site's DB restored from its backup", "site_id", siteID)
			} else {
				slog.ErrorContext(siteCtx, "Site is unavailable, as its DB could not be restored", "site_id", siteID, "reason", reason)
			}
			db.Logs.SiteDBMissingEvent(siteCtx, siteID, reason == "", reason)
			return nil
		})
	}
	_ = g.Wait()
}

// restoreSite downloads the site's latest backup beside its folder, puts its DB in place and opens it, and is whether
// it had a backup. A DB already there, which did not open, is moved aside first, and put back if the restored one does
// not open either, so a DB a later release can open, as one whose migration failed, is never lost.
func (db *ControlDB) restoreSite(ctx context.Context, siteID string, download s3utils.DownloadFunc) (bool, error) {
	path := sitedb.GetPath(siteID, db.ServerConfig)
	folder := filepath.Dir(path)
	if err := utils.MkDirs(folder); err != nil {
		return false, err
	}
	// Named like a restore's staging folder, so one left by a start killed part way is cleaned up like those
	dir, err := os.MkdirTemp(filepath.Dir(folder), "."+filepath.Base(folder)+"-restore-")
	if err != nil {
		return false, fmt.Errorf("cannot create staging dir: %w", err)
	}
	defer os.RemoveAll(dir)
	// Downloaded to a path in dir that is not there yet, so the download's own staging folder, made beside it, is in
	// dir too and removed with it
	downloaded := filepath.Join(dir, "site")
	if _, found, err := download(ctx, sitedb.GetS3SitePath(siteID, db.ServerConfig), downloaded); err != nil || !found {
		return false, err
	}
	return true, db.replaceSiteDB(ctx, siteID, filepath.Join(downloaded, filepath.Base(path)))
}

// ErrDBDoesNotOpen is a DB put in place of a site's that does not open or migrate, so the one there is put back
var ErrDBDoesNotOpen = errors.New("the DB does not open or migrate")

// replaceSiteDB puts the DB at staged, on the same disk, in place of the site's, and opens it. A DB there that did not
// open is moved aside first, and put back if the one at staged does not open either.
func (db *ControlDB) replaceSiteDB(ctx context.Context, siteID string, staged string) error {
	path := sitedb.GetPath(siteID, db.ServerConfig)
	aside := fmt.Sprintf("%s.unopened-%d", path, time.Now().UnixMilli())
	if err := moveDB(path, aside); err != nil {
		return fmt.Errorf("cannot move the DB that did not open aside: %w", err)
	}
	// A rename on the same disk, so the site's DB is there whole or not at all
	if err := os.Rename(staged, path); err != nil {
		return errors.Join(fmt.Errorf("there is no DB to put in place: %w", err), moveDB(aside, path))
	}
	siteDB, err := NewSiteDB(ctx, siteID, db.ServerConfig)
	if err != nil {
		return errors.Join(fmt.Errorf("%w: %w", ErrDBDoesNotOpen, err), utils.DeleteFiles(dbFiles(path)), moveDB(aside, path))
	}
	db.sites.add(siteDB)
	return nil
}

type SiteCreateResult struct {
	SiteDB          *SiteDB
	AdminPassword   string
	TotpSecret      string
	PwdNSToken      string
	ReadOnlyNSToken string
	BackupPassword  string
}

// ErrSiteIDTaken is a site ID picked for a new site that a site, in any state, already has
var ErrSiteIDTaken = fmt.Errorf("that site ID is taken")

func (db *ControlDB) CreateSite(ctx context.Context) (*SiteCreateResult, error) {
	return db.createSite(ctx, "")
}

// CreateSiteWithID creates a site at a site ID picked for it, such as a vanity one for a special user. It is 8
// lowercase letters like every site's, and one already taken is refused.
func (db *ControlDB) CreateSiteWithID(ctx context.Context, subdomain string) (*SiteCreateResult, error) {
	if !utils.SyntacticallyValidateSiteID(subdomain) {
		return nil, fmt.Errorf("site ID %q is not %d lowercase letters", subdomain, utils.SITE_ID_LENGTH)
	}
	return db.createSite(ctx, subdomain)
}

// createSite creates a site at subdomain, or at a random one when it is ""
func (db *ControlDB) createSite(ctx context.Context, subdomain string) (*SiteCreateResult, error) {
	db.createSiteLock.Lock()
	defer db.createSiteLock.Unlock()

	if subdomain != "" {
		if db.SubdomainUsed(ctx, subdomain) {
			return nil, ErrSiteIDTaken
		}
	} else {
		subdomain = utils.NextSiteSubdomain(db.ServerConfig.IsDevOrTest())
		if db.SubdomainUsed(ctx, subdomain) {
			// Try Again with an actual random ID
			subdomain = utils.NextSiteSubdomain(false)
			if db.SubdomainUsed(ctx, subdomain) {
				return nil, fmt.Errorf("site already exists")
			}
		}
	}

	backupPassword, backupKeyHash, err := security.SecureCredentialsWithPrefix(subdomain+":", db.ServerConfig.GetBcryptCost())
	if err != nil {
		return nil, fmt.Errorf("cannot generate backup key hash: %w", err)
	}

	siteDB, err := NewSiteDB(ctx, subdomain, db.ServerConfig)
	if err != nil {
		// Nothing of the new site was kept, so its half made DB file goes too
		_ = utils.DeleteFiles([]string{sitedb.GetPath(subdomain, db.ServerConfig), sitedb.GetBackupPath(subdomain, db.ServerConfig)})
		return nil, fmt.Errorf("Site DB Creation Error: %w", err)
	}

	// The open sites are held until the site's DB is added, so its row is never found without its DB open
	db.sites.mu.Lock()
	defer db.sites.mu.Unlock()

	adminIdentity, pwdIdentity, readOnlyIdentity, err := db.createSiteRows(ctx, subdomain, backupKeyHash)
	if err != nil {
		// Nothing of the site was kept, so its new DB file goes too
		siteDB.TryCloseAndDelete()
		return nil, err
	}

	db.sites.bySubdomain[subdomain] = siteDB
	db.Logs.SiteCreatedEvent(ctx, subdomain)
	// Its tables are measured now, a quick read of so new a DB, so its pages show them before the resource check runs
	if err := db.RecordSiteTableSizes(ctx, []*SiteDB{siteDB}); err != nil {
		slog.ErrorContext(ctx, "Cannot measure a new site's tables", "site_id", subdomain, "error", err)
	}

	return &SiteCreateResult{
		SiteDB:          siteDB,
		AdminPassword:   adminIdentity.Password,
		TotpSecret:      *adminIdentity.TotpSecret,
		PwdNSToken:      *pwdIdentity.NSToken,
		ReadOnlyNSToken: *readOnlyIdentity.NSToken,
		BackupPassword:  backupPassword,
	}, nil
}

// DeleteSites marks the sites deleted, then closes and removes each one's DB files. A file that cannot be removed is
// only logged, so a failure part way leaves the sites marked deleted with some files left behind. It is the IDs of
// the push credentials it deleted, whose tokens the caller forgets (push.Forget, which this package cannot import).
func (db *ControlDB) DeleteSites(ctx context.Context, subdomains []string) ([]int64, error) {
	if len(subdomains) == 0 {
		return nil, nil
	}
	bytes, _ := json.Marshal(subdomains)
	deletedSubdomains, err := db.Queries.DeleteSites(ctx, controldb.DeleteSitesParams{
		JsonEach: string(bytes),
	})

	if err != nil {
		return nil, fmt.Errorf("cannot delete site: %w", err)
	}

	slog.Info("Deleting sites", "requested", subdomains, "deleted", deletedSubdomains)

	// Its identities, with their credentials and their devices' push tokens, its push credentials and its alarm
	// machines go with it; an archived site keeps them, as it can be brought back
	var pushCredentials []int64
	for _, subdomain := range deletedSubdomains {
		ids, err := db.Queries.DeleteSitePushCredentials(ctx, controldb.DeleteSitePushCredentialsParams{SiteID: &subdomain})
		if err != nil {
			return pushCredentials, fmt.Errorf("cannot delete site %s's push credentials: %w", subdomain, err)
		}
		pushCredentials = append(pushCredentials, ids...)
		if err := db.Queries.DeleteAllSiteIdentities(ctx, controldb.DeleteAllSiteIdentitiesParams{SiteID: subdomain}); err != nil {
			return pushCredentials, fmt.Errorf("cannot delete site %s's identities: %w", subdomain, err)
		}
		if err := db.DeleteSiteAlarms(ctx, subdomain, nil); err != nil {
			return pushCredentials, fmt.Errorf("cannot delete site %s's alarms: %w", subdomain, err)
		}
	}

	// Close the DB and remove from the map. An unavailable site has no open DB: it is not restored any more, and
	// the DB files it has go too
	for _, subdomain := range deletedSubdomains {
		files := append(dbFiles(sitedb.GetPath(subdomain, db.ServerConfig)), sitedb.GetBackupPath(subdomain, db.ServerConfig))
		if site := db.sites.remove(subdomain); site != nil {
			site.Close()
		}
		db.unavailable.forget(subdomain)

		err := utils.DeleteFiles(files)
		if err != nil {
			slog.Error("Failed to delete site db files", "subdomain", subdomain, "error", err)
		} else {
			slog.Info("Deleted site db files", "subdomain", subdomain)
		}
	}

	return pushCredentials, nil
}

// ArchiveSite backs up a site's DB and uploads it, with upload, to its archive path, then marks the site archived and
// deletes its DB, so it is no longer served or backed up. The copy is kept as its backup here, which HydrateSite
// restores from first. A server without S3 has no upload, so it archives no site.
func (db *ControlDB) ArchiveSite(ctx context.Context, subdomain string, upload s3utils.UploadFunc) error {
	site := db.sites.get(subdomain)
	if site == nil {
		return fmt.Errorf("site %s is not open", subdomain)
	}
	// Backed up to a folder of its own beside the site's backup file, on the same disk, as the backup job can be
	// rewriting that file at the same time
	if err := utils.MkParentDirs(site.BackupPath); err != nil {
		return fmt.Errorf("cannot make a folder to archive site %s: %w", subdomain, err)
	}
	dir, err := os.MkdirTemp(filepath.Dir(site.BackupPath), ".archive-*")
	if err != nil {
		return fmt.Errorf("cannot make a folder to archive site %s: %w", subdomain, err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, filepath.Base(site.BackupPath))
	if err := backup.CompressedBackup(ctx, site.SQLiteDB, path); err != nil {
		return fmt.Errorf("cannot back up site %s: %w", subdomain, err)
	}
	if err := upload(ctx, sitedb.GetS3ArchivePath(subdomain, db.ServerConfig), s3utils.SiteRetention, []string{path}); err != nil {
		return fmt.Errorf("cannot upload the archive of site %s: %w", subdomain, err)
	}
	bytes, _ := json.Marshal([]string{subdomain})
	if _, err := db.Queries.ArchiveSites(ctx, controldb.ArchiveSitesParams{JsonEach: string(bytes)}); err != nil {
		return fmt.Errorf("cannot archive site %s: %w", subdomain, err)
	}

	db.sites.remove(subdomain)
	site.Close()
	if err := os.Rename(path, site.BackupPath); err != nil {
		slog.ErrorContext(ctx, "Failed to keep the archive of a site here", "subdomain", subdomain, "error", err)
	}
	if err := utils.DeleteFiles(dbFiles(site.Path)); err != nil {
		slog.ErrorContext(ctx, "Failed to delete archived site db files", "subdomain", subdomain, "error", err)
	}
	return nil
}

// HydrateSite brings an archived site back: it restores the site's DB from its backup here, kept when it was archived,
// or else, when there is none or it does not decompress, downloads, with download, its archive from S3, opens it,
// migrating it, and makes the site live again. A nil download, as without S3, restores only from the backup here. A DB
// that does not open or migrate makes it live but unavailable, see MakeSiteUnavailableFor. A site that is not archived
// is refused before any file is written.
func (db *ControlDB) HydrateSite(ctx context.Context, subdomain string, download s3utils.DownloadFunc) error {
	db.createSiteLock.Lock()
	defer db.createSiteLock.Unlock()
	if db.sites.get(subdomain) != nil {
		return fmt.Errorf("site %s is already open", subdomain)
	}
	// A site that is not archived has no DB to restore: one that is live but unavailable has its DB kept here, which a
	// second restore would write over and then delete
	if row, err := db.Queries.GetSiteInAnyState(ctx, controldb.GetSiteInAnyStateParams{ID: subdomain}); err != nil {
		return fmt.Errorf("cannot read site %s: %w", subdomain, err)
	} else if err := sitelife.States.Can(row.State, "restore"); err != nil {
		return fmt.Errorf("site %s: %w", subdomain, err)
	}
	path, backupPath := sitedb.GetPath(subdomain, db.ServerConfig), sitedb.GetBackupPath(subdomain, db.ServerConfig)
	var hereErr error
	here := utils.FileExists(backupPath)
	if here {
		hereErr = backup.Decompress(backupPath, path)
	}
	switch {
	case here && hereErr == nil:
	case here && download == nil:
		return fmt.Errorf("cannot restore site %s from its backup here: %w", subdomain, hereErr)
	case download == nil:
		return fmt.Errorf("site %s has no archive here, and S3 is off", subdomain)
	default:
		if hereErr != nil {
			// A damaged backup here would fail each time, though S3 has the archive
			slog.WarnContext(ctx, "Site's backup here does not decompress, so its archive is downloaded", "site_id", subdomain, "error", hereErr)
		}
		if _, found, err := download(ctx, sitedb.GetS3ArchivePath(subdomain, db.ServerConfig), filepath.Dir(path)); err != nil {
			return fmt.Errorf("cannot download the archive of site %s: %w", subdomain, err)
		} else if !found || !utils.FileExists(path) {
			return fmt.Errorf("site %s has no archive", subdomain)
		}
	}
	// A DB restored that does not open or migrate, as one archived long ago, still makes the site live again, but
	// unavailable, with its DB kept here, so its page offers the fixes: download, fix and upload it, restore a backup or
	// make a new empty DB
	siteDB, openErr := NewSiteDB(ctx, subdomain, db.ServerConfig)
	result, err := db.Queries.HydrateSite(ctx, controldb.HydrateSiteParams{ID: subdomain})
	if err == nil {
		if rows, _ := result.RowsAffected(); rows == 0 {
			err = fmt.Errorf("site %s is not archived", subdomain)
		}
	}
	if err != nil {
		if siteDB != nil {
			siteDB.Close()
		}
		// The archive is still here or in S3, so the copy restored from it goes
		_ = utils.DeleteFiles(dbFiles(path))
		return err
	}
	if openErr != nil {
		slog.ErrorContext(ctx, "Restored site's DB does not open, so the site is unavailable", "site_id", subdomain, "error", openErr)
		db.MakeSiteUnavailableFor(subdomain, openErr)
		return nil
	}

	db.sites.add(siteDB)
	return nil
}

// createSiteRows writes the site and its default identities in one transaction, so a failure part way, such as the
// request being cancelled, leaves none of them
func (db *ControlDB) createSiteRows(ctx context.Context, subdomain string, backupKeyHash string) (*IdentityValues, *IdentityValues, *IdentityValues, error) {
	tx, err := db.SQLiteDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("cannot create site: %w", err)
	}
	defer tx.Rollback()
	q := db.Queries.WithTx(tx)

	if _, err := q.CreateSite(ctx, controldb.CreateSiteParams{ID: subdomain, BackupKeyHash: backupKeyHash}); err != nil {
		return nil, nil, nil, fmt.Errorf("cannot create site: %w", err)
	}
	adminIdentity, pwdIdentity, readOnlyIdentity, err := createSiteIdentities(db, ctx, q, subdomain)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("cannot create admin identity: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, nil, fmt.Errorf("cannot create site: %w", err)
	}
	return adminIdentity, pwdIdentity, readOnlyIdentity, nil
}
