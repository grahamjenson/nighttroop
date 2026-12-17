package db

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"nighttroop.t1d.nz/data/sql/controldb"
)

// recordsKeptFor is how long the control setting max_workflow_records of a site is used after it is read, so the
// steps of a site's workflows read its row at most this often. A change by SetSiteControlSettings is used at once.
const recordsKeptFor = time.Minute

// recordsKept are how many records the workflows of each site keep, by site ID, and when each was read
type recordsKept struct {
	mu     sync.Mutex
	bySite map[string]recordsRead
}

type recordsRead struct {
	most int64
	at   time.Time
}

// MaxWorkflowRecords is how many records each workflow of a site keeps: its control setting in effect, read from the
// site's row at most once in recordsKeptFor. A site with no row, as one that is deleted, has the default. If the row
// cannot be read, it is an error, not the default, as the site can be set to keep more than the default.
func (db *ControlDB) MaxWorkflowRecords(ctx context.Context, siteID string) (int64, error) {
	db.recordsKept.mu.Lock()
	defer db.recordsKept.mu.Unlock()
	if read, ok := db.recordsKept.bySite[siteID]; ok && time.Since(read.at) < recordsKeptFor {
		return read.most, nil
	}
	site, err := db.Queries.GetSiteInAnyState(ctx, controldb.GetSiteInAnyStateParams{ID: siteID})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	if db.recordsKept.bySite == nil || len(db.recordsKept.bySite) >= maxSitesRecordsKept {
		db.recordsKept.bySite = map[string]recordsRead{}
	}
	most := site.ControlSettings().WorkflowRecords() // a nil site has the default
	db.recordsKept.bySite[siteID] = recordsRead{most: most, at: time.Now()}
	return most, nil
}

// maxSitesRecordsKept is how many sites recordsKept holds before it is emptied, so the sites that are deleted do not
// stay in it
const maxSitesRecordsKept = 10_000

// SetSiteControlSettings replaces the control settings of a site of any state but deleted, as they are stored, and is
// whether there is such a site. The next step of each workflow of the site keeps the records they say.
func (db *ControlDB) SetSiteControlSettings(ctx context.Context, siteID string, stored string) (bool, error) {
	rows, err := db.Queries.UpdateSiteControlSettings(ctx, controldb.UpdateSiteControlSettingsParams{ID: siteID, ControlSettingsJson: stored})
	db.recordsKept.mu.Lock()
	defer db.recordsKept.mu.Unlock()
	delete(db.recordsKept.bySite, siteID)
	return rows > 0, err
}
