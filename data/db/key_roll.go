package db

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/s3utils"
	"nighttroop.t1d.nz/utils/security"
)

type secretRow = controldb.GetSecretsByKeyPrefixRow

// storedSecrets are the columns that hold a secret encrypted with the server's keys, as GetSecretsByKeyPrefix names them: what
// each is encrypted for, and the query that gives its row the secret encrypted again. A new encrypted column is added
// here and to the queries of key_roll.sql, or a key roll leaves it under the old key.
var storedSecrets = map[string]struct {
	purpose security.Purpose
	move    func(ctx context.Context, q *controldb.Queries, row *secretRow, enc string) (int64, error)
}{
	"control_identities.totp_secret_enc": {security.PurposeTOTP, func(ctx context.Context, q *controldb.Queries, row *secretRow, enc string) (int64, error) {
		return q.MoveControlIdentityTOTP(ctx, controldb.MoveControlIdentityTOTPParams{New: enc, ID: row.RowID, Old: row.Enc})
	}},
	"control_identities.email_enc": {security.PurposeControlEmail, func(ctx context.Context, q *controldb.Queries, row *secretRow, enc string) (int64, error) {
		return q.MoveControlIdentityEmail(ctx, controldb.MoveControlIdentityEmailParams{New: &enc, ID: row.RowID, Old: &row.Enc})
	}},
	"sites.email_enc": {security.PurposeSiteEmail, func(ctx context.Context, q *controldb.Queries, row *secretRow, enc string) (int64, error) {
		return q.MoveSiteEmail(ctx, controldb.MoveSiteEmailParams{New: &enc, SiteID: row.SiteID, Old: &row.Enc})
	}},
	"site_identities.totp_secret_enc": {security.PurposeTOTP, func(ctx context.Context, q *controldb.Queries, row *secretRow, enc string) (int64, error) {
		return q.MoveSiteIdentityTOTP(ctx, controldb.MoveSiteIdentityTOTPParams{New: enc, ID: row.RowID, Old: row.Enc})
	}},
	"push_credentials.secret_enc": {security.PurposePushSecret, func(ctx context.Context, q *controldb.Queries, row *secretRow, enc string) (int64, error) {
		return q.MovePushCredentialSecret(ctx, controldb.MovePushCredentialSecretParams{New: &enc, ID: row.RowID, Old: &row.Enc})
	}},
	"push_registrations.token_enc": {security.PurposePushToken, func(ctx context.Context, q *controldb.Queries, row *secretRow, enc string) (int64, error) {
		return q.MovePushRegistrationToken(ctx, controldb.MovePushRegistrationTokenParams{New: enc, ID: row.RowID, Old: row.Enc})
	}},
	"site_connectors.url_or_username_enc": {security.PurposeConnector, func(ctx context.Context, q *controldb.Queries, row *secretRow, enc string) (int64, error) {
		return q.MoveConnectorURLOrUsername(ctx, controldb.MoveConnectorURLOrUsernameParams{New: &enc, SiteID: row.SiteID, Type: consts.ConnectorType(row.Type), Old: &row.Enc})
	}},
	"site_connectors.password_enc": {security.PurposeConnector, func(ctx context.Context, q *controldb.Queries, row *secretRow, enc string) (int64, error) {
		return q.MoveConnectorPassword(ctx, controldb.MoveConnectorPasswordParams{New: &enc, SiteID: row.SiteID, Type: consts.ConnectorType(row.Type), Old: &row.Enc})
	}},
}

// KeyMigrateBatch is how many stored secrets a move to the primary generation reads at a time, and KeyMigratePause how
// long it waits between two batches, so the server answers requests while it moves them
var KeyMigrateBatch, KeyMigratePause = int64(100), time.Second

// ErrKeyMigrationRunning is why MigrateSecrets starts no second move
var ErrKeyMigrationRunning = errors.New("the stored secrets are being moved to the primary generation of keys")

// ErrS3Off is why MigrateBackups moves no backup: S3 is off, so the server reads and writes none
var ErrS3Off = errors.New("S3 is off")

// The scopes of a move of stored secrets: those of no site, those of one site, and those of every site. And of a move
// of backups in S3: that of one site, and that of every site.
const (
	MigrateControl = "control"
	MigrateSite    = "site"
	MigrateSites   = "sites"
	MigrateBackup  = "backup"
	MigrateBackups = "backups"
)

// MigrateSecrets starts a move of stored secrets to the primary generation of keys, for by: those of no site, of the
// one site, or of each site, a site at a time. It encrypts again each one that another generation encrypted, a batch
// at a time with a pause after each. One runs at a time, and db.KeyMigration is how far it is. Each row is moved by
// itself, only while it holds what was read, and stays readable, so a move that a restart ends loses nothing, and is
// started again. It ends with an event.
func (db *ControlDB) MigrateSecrets(ctx context.Context, by, scope, site string) error {
	db.keySetsLock.Lock()
	defer db.keySetsLock.Unlock()
	if last := db.KeyMigration.Load(); last != nil && last.Running {
		return ErrKeyMigrationRunning
	}
	counts, _, err := db.StoredSecretsByGeneration(ctx)
	if err != nil {
		return err
	}
	_, primary, _ := db.ServerConfig.Security.InUse()
	delete(counts, primary.Name)
	delete(counts, "")
	state := security.KeyMigration{By: by, Scope: scope, Site: site, From: strings.Join(slices.Sorted(maps.Keys(counts)), ", "), To: primary.Name, Sites: 1, Running: true}
	db.KeyMigration.Store(&state)
	go db.reEncryptSecrets(context.WithoutCancel(ctx), state)
	return nil
}

// MigrateBackups starts a move of backups in S3 to the primary generation of keys, for by: the backup of the one site,
// or of each site that is not deleted, a site at a time with a pause after each one written again. It shares
// db.KeyMigration with MigrateSecrets, so one move of either runs at a time. A backup already under the primary is
// left, so a move that a restart ends is started again. It ends with an event.
func (db *ControlDB) MigrateBackups(ctx context.Context, by, scope, site string, s3 *s3utils.S3Client) error {
	db.keySetsLock.Lock()
	defer db.keySetsLock.Unlock()
	if last := db.KeyMigration.Load(); last != nil && last.Running {
		return ErrKeyMigrationRunning
	}
	if !db.ServerConfig.Status.S3Working {
		return ErrS3Off
	}
	sites := []string{site}
	if scope == MigrateBackups {
		var err error
		if sites, err = db.Queries.GetSiteIDsWithBackups(ctx); err != nil {
			return err
		}
	}
	_, primary, _ := db.ServerConfig.Security.InUse()
	state := security.KeyMigration{By: by, Scope: scope, Site: site, To: primary.Name, Sites: len(sites), Running: true}
	db.KeyMigration.Store(&state)
	go db.moveBackups(context.WithoutCancel(ctx), state, sites, s3)
	return nil
}

// moveBackups is the move MigrateBackups starts. A site whose backup cannot be moved is logged and passed, and the
// move then ends as stopped. It stops if a promote changed the primary: the admin starts a move to the new one.
func (db *ControlDB) moveBackups(ctx context.Context, state security.KeyMigration, sites []string, s3 *s3utils.S3Client) {
	var err error
	for _, site := range sites {
		if _, primary, _ := db.ServerConfig.Security.InUse(); primary.Name != state.To || !db.ServerConfig.Status.S3Working {
			err = errors.New("a promote changed the primary generation of keys, or S3 went off")
			break
		}
		moved, failed := db.moveBackup(ctx, site, s3)
		if failed != nil {
			slog.ErrorContext(ctx, "Cannot move a site's backup to the primary generation of keys", "site_id", site, "error", failed)
			err = failed
			continue
		}
		state.SitesDone++
		if moved {
			state.Moved++
		}
		db.KeyMigration.Store(new(state))
		if moved {
			time.Sleep(KeyMigratePause)
		}
	}
	state.Running, state.Stopped = false, err != nil
	db.KeyMigration.Store(&state)
	slog.InfoContext(ctx, "Moved backups to the primary generation of keys", "migration", state, "error", err)
	db.Logs.KeySetMigratedEvent(ctx, state)
}

// moveBackup makes the backup a site would be restored from one that the primary generation encrypted, and is
// whether it wrote it again. A site with a DB open is backed up again, as the backup job does, so a backup that job
// uploads meanwhile is never replaced by an older one. An archived site has no DB here: its archive is encrypted
// again from S3 (ReEncryptBackup), and no restore of it runs meanwhile, as HydrateSite waits for createSiteLock, so no
// later archive is replaced either.
func (db *ControlDB) moveBackup(ctx context.Context, siteID string, s3 *s3utils.S3Client) (bool, error) {
	db.createSiteLock.Lock()
	unlock := sync.OnceFunc(db.createSiteLock.Unlock)
	defer unlock()
	row, err := db.Queries.GetSiteInAnyState(ctx, controldb.GetSiteInAnyStateParams{ID: siteID})
	if err != nil || row.State == "deleted" {
		return false, err
	}
	archived, key := row.State == "archived", sitedb.GetS3SitePath(siteID, db.ServerConfig)
	if archived {
		key = sitedb.GetS3ArchivePath(siteID, db.ServerConfig)
	} else {
		unlock()
	}
	found, under, err := s3.BackupUnderPrimary(ctx, key)
	if err != nil || !found || under {
		return false, err
	}
	if archived {
		return true, s3.ReEncryptBackup(ctx, key, sitedb.GetBackupPath(siteID, db.ServerConfig))
	}
	site := db.sites.get(siteID)
	if site == nil {
		return false, fmt.Errorf("site %s has no DB open, so no new backup of it is made", siteID)
	}
	if err := site.Backup(ctx); err != nil {
		return false, err
	}
	return true, s3.UploadFilesToS3(ctx, key, s3utils.SiteRetention, []string{site.BackupPath})
}

// reEncryptSecrets is the move MigrateSecrets starts: one site, or the secrets of no site, after another. It stops
// if a promote changed the primary: the admin starts a move to the new one.
func (db *ControlDB) reEncryptSecrets(ctx context.Context, state security.KeyMigration) {
	sites, err := []string{state.Site}, error(nil)
	if state.Scope == MigrateSites {
		var rows []*controldb.GetSecretSitesByKeyPrefixRow
		rows, err = db.Queries.GetSecretSitesByKeyPrefix(ctx, controldb.GetSecretSitesByKeyPrefixParams{Prefix: db.ServerConfig.Security.PrimaryKeyPrefix(), Limit: -1})
		sites = nil
		for _, row := range rows {
			if row.SiteID != "" && row.Under < row.Secrets {
				sites = append(sites, row.SiteID)
			}
		}
		state.Sites = len(sites)
	}
	for _, site := range sites {
		if err = db.reEncryptSite(ctx, &state, site); err != nil {
			break
		}
		state.SitesDone++
	}
	state.Running, state.Stopped = false, err != nil
	db.KeyMigration.Store(&state)
	slog.InfoContext(ctx, "Moved stored secrets to the primary generation of keys", "migration", state, "error", err)
	db.Logs.KeySetMigratedEvent(ctx, state)
}

// reEncryptSite moves the stored secrets of one site, or with "" of no site. A secret that no generation decrypts, or
// that was saved since it was read, is left and paged past. Rows saved or removed meanwhile shift the pages after
// those, so it then reads from the top again until it moves nothing.
func (db *ControlDB) reEncryptSite(ctx context.Context, state *security.KeyMigration, site string) error {
	skip, movedInPass := int64(0), 0
	for {
		moved, read, err := db.reEncryptBatch(ctx, state.To, site, skip)
		state.Moved, movedInPass, skip = state.Moved+moved, movedInPass+moved, skip+int64(read-moved)
		db.KeyMigration.Store(new(*state))
		time.Sleep(KeyMigratePause)
		if last := int64(read) < KeyMigrateBatch; err != nil || last && (movedInPass == 0 || skip == 0) {
			return err
		} else if last {
			skip, movedInPass = 0, 0
		}
	}
}

// reEncryptBatch encrypts again, with the primary generation's key, the next stored secrets of the site after skip
// that another generation encrypted, and is how many it moved and read. No promote runs during it.
func (db *ControlDB) reEncryptBatch(ctx context.Context, to, site string, skip int64) (moved, read int, err error) {
	db.keySetsLock.Lock()
	defer db.keySetsLock.Unlock()
	sec := db.ServerConfig.Security
	if _, primary, _ := sec.InUse(); primary.Name != to {
		return 0, 0, errors.New("a promote changed the primary generation of keys")
	}
	rows, err := db.Queries.GetSecretsByKeyPrefix(ctx, controldb.GetSecretsByKeyPrefixParams{Prefix: sec.PrimaryKeyPrefix(), SiteID: &site, Limit: KeyMigrateBatch, Skip: skip})
	for _, row := range rows {
		secret := storedSecrets[row.Kind]
		plaintext, err := sec.DecryptFor(secret.purpose, row.SiteID, row.Enc)
		if err != nil {
			continue
		}
		enc, err := sec.EncryptFor(secret.purpose, row.SiteID, plaintext)
		if err != nil {
			return moved, len(rows), err
		}
		n, err := secret.move(ctx, db.Queries, row, enc)
		if err != nil {
			return moved, len(rows), fmt.Errorf("cannot keep %s encrypted again: %w", row.Kind, err)
		}
		moved += int(n)
	}
	return moved, len(rows), err
}

// secretName names a stored secret by where it is, with none of it
func secretName(row *secretRow) string {
	return fmt.Sprintf("%s (site %q, row %d, connector %q)", row.Kind, row.SiteID, row.RowID, row.Type)
}

// StoredSecretsByGeneration is how many stored secrets each generation of keys the server has encrypted, by its name,
// with those that none of them decrypts under "", as after a KEY_SET_<NAME> was removed too early. It names at most
// 1000 of those. It
// decrypts nothing and moves nothing: it reads how each ciphertext starts, which says the key that made it. The
// primary generation's share of them all is how far the secrets have moved to it.
func (db *ControlDB) StoredSecretsByGeneration(ctx context.Context) (counts map[string]int64, unreadable []string, err error) {
	generationOf := map[string]string{}
	for _, generation := range db.ServerConfig.Security.Generations() {
		for _, prefix := range generation.EncryptionKeyPrefixes() {
			generationOf[prefix] = generation.Name
		}
	}
	rows, err := db.Queries.CountSecretsByKeyPrefix(ctx)
	if err != nil {
		return nil, nil, err
	}
	counts, named := map[string]int64{}, map[string]bool{}
	for _, row := range rows {
		name, has := generationOf[row.Prefix]
		counts[name] += row.Secrets
		// A prefix is named once: the rows of a prefix are those of all its columns
		if has || named[row.Prefix] {
			continue
		}
		named[row.Prefix] = true
		lost, err := db.Queries.GetSecretsByKeyPrefix(ctx, controldb.GetSecretsByKeyPrefixParams{Prefix: row.Prefix, Under: true, Limit: 1000})
		if err != nil {
			return counts, unreadable, err
		}
		for _, secret := range lost[:min(len(lost), 1000-len(unreadable))] {
			unreadable = append(unreadable, secretName(secret))
		}
	}
	return counts, unreadable, nil
}
