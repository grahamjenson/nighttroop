package db

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/consts"

	"nighttroop.t1d.nz/utils/aslog"
)

// FlushFrom writes buffer's held logs, for a test to write its own buffer's rather than the server's shared one
func (l *LogsDB) FlushFrom(buffer *aslog.Buffer) { l.flush(buffer) }

// LockEmailLinkTakes holds an owner's lock of TakeEmailLink, and is the unlock
func LockEmailLinkTakes(of WorkflowOf) (unlock func()) { return emailLinkTakes.lock(of.key()) }

// OpenSite puts site's DB with the server's open ones, for a test to stand in a DB on disk for one in memory
func (db *ControlDB) OpenSite(site *SiteDB) { db.sites.add(site) }

// ThinSiteSince thins site as the job does, looking at its device reports written since since
func ThinSiteSince(ctx context.Context, site *SiteDB, since int64) error {
	return thinSite(ctx, site, since)
}

// StartSetupIfNoAdmin checks again, as the server does as it starts, whether it has an admin or is to be set up
func (db *ControlDB) StartSetupIfNoAdmin(ctx context.Context) error {
	return db.startSetupIfNoAdmin(ctx)
}

// SetSizeKB makes sizeKB the site DB's size, for a test of a DB in memory
func (db *SiteDB) SetSizeKB(sizeKB func() *int64) { db.sizeKB = sizeKB }

// FailSiteIdentitiesAfterAdmin makes a new site's first identities fail once its admin is written, for the rest of the
// test, as a second identity that cannot be made would
func FailSiteIdentitiesAfterAdmin(t *testing.T) {
	createSiteIdentities = func(db *ControlDB, ctx context.Context, q *controldb.Queries, subdomain string) (*IdentityValues, *IdentityValues, *IdentityValues, error) {
		if _, err := db.CreateSiteIdentity(ctx, q, subdomain, consts.FIRST_ADMIN_NAME, consts.IdentityRoleAdmin, nil); err != nil {
			return nil, nil, nil, err
		}
		return nil, nil, nil, errors.New("cannot create the site's second identity")
	}
	t.Cleanup(func() { createSiteIdentities = (*ControlDB).createSiteDefaultIdentities })
}

// PackageDays is packageDays, for a test to say since when
func (db *ControlDB) PackageDays(ctx context.Context, site *SiteDB, since int64, now time.Time) error {
	return db.packageDays(ctx, site, since, now)
}

// StoredSecretKinds are the columns MigrateSecrets moves to the primary key
func StoredSecretKinds() []string {
	return slices.Sorted(maps.Keys(storedSecrets))
}

// SetMaxRunWait makes a run of the workflows wait for its sends for d, until the test ends
func SetMaxRunWait(t testing.TB, d time.Duration) {
	was := maxRunWait
	maxRunWait = d
	t.Cleanup(func() { maxRunWait = was })
}

// FailDeleteOfOldWorkflowRecords makes each delete of a workflow's old records fail with err, until the test ends, as
// a disk that is full would
func FailDeleteOfOldWorkflowRecords(t testing.TB, err error) {
	deleteOldRecords = func(*workflowdb.Queries, context.Context, workflowdb.DeleteWorkflowRecordsUpToParams) (int64, error) {
		return 0, err
	}
	t.Cleanup(func() { deleteOldRecords = (*workflowdb.Queries).DeleteWorkflowRecordsUpTo })
}

// Expire parks an effect that expired, as a run does of each one it read
func (r *WorkflowRunner) Expire(ctx context.Context, effect *workflowdb.WorkflowEffect, now int64) (bool, error) {
	_, parked, err := r.expire(ctx, effect, now)
	return parked, err
}
