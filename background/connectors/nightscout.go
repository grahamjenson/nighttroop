package connectors

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"nighttroop.t1d.nz/clients/nightscout_client"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/server/nightscoutapi/nscollections"
	"nighttroop.t1d.nz/server/nightscoutapi/nsquery"
	"nighttroop.t1d.nz/server/nightscoutapi/nsutils"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/security"
)

// nightscoutClient is a site's Nightscout client, kept between syncs so its JWT is reused
// until it expires rather than requested every sync. Its lock stops two syncs using it at once.
type nightscoutClient struct {
	sync.Mutex
	url, token string
	*nightscout_client.Client
	// lastModified is Nightscout's lastModified for each collection when it was last read; a new client reads them all
	lastModified map[nsutils.Collection]int64
	// nextEntryAt is when the next entry is due, in Unix ms, or 0 when it is not known (see timeNextEntry),
	// lastTimedSync when a timed sync was last queued, and lastSyncTook how many ms the last sync took. They and syncing
	// are read without the lock, as a sync can hold it for a while.
	nextEntryAt, lastTimedSync, lastSyncTook atomic.Int64
	syncing                                  atomic.Bool
	// swapTried is whether the client has tried to swap its credential for a read only token, which it does one time
	swapTried bool
}

// nightscoutClientFor returns the site's kept client, or a new one when there is none or its URL or token has changed.
// There is at most one per site, so saving new details many times does not grow them, and at most maxNightscoutClients.
func (b *ConnectorJobManager) nightscoutClientFor(jobInfo *ConnectorJobInfo) *nightscoutClient {
	b.nightscoutClientsLock.Lock()
	defer b.nightscoutClientsLock.Unlock()
	c, _ := b.nightscoutClients.Get(jobInfo.SiteID)
	if c == nil || c.url != jobInfo.urlOrUsername || c.token != jobInfo.password {
		c = &nightscoutClient{url: jobInfo.urlOrUsername, token: jobInfo.password, Client: nightscout_client.NewClient(jobInfo.urlOrUsername, jobInfo.password, nightscout_client.ClientOptions{AllowLocalAddresses: b.config.IsDev()}), lastModified: map[nsutils.Collection]int64{}}
		b.nightscoutClients.Add(jobInfo.SiteID, c)
	}
	return c
}

// syncNightscout copies the changed collections' newest documents into the site, returning how many were new, and
// times when the next entry is due
func (b *ConnectorJobManager) syncNightscout(jobInfo *ConnectorJobInfo) (added int, err error) {
	nsc := b.nightscoutClientFor(jobInfo)
	nsc.Lock()
	defer nsc.Unlock()
	nsc.syncing.Store(true)
	defer func(started time.Time) {
		nsc.lastSyncTook.Store(time.Since(started).Milliseconds())
		nsc.syncing.Store(false)
	}(time.Now())

	ctx, cancel := context.WithTimeout(jobInfo.ctx, syncTimeout)
	defer cancel()
	if !nsc.swapTried {
		nsc.swapTried = true
		b.keepReadOnlyToken(ctx, nsc, jobInfo)
	}

	// One small call says which collections have changed, so unchanged ones are not read every sync
	lastModified, err := nsc.GetLastModified(ctx)
	defer func() { nsc.timeNextEntry(lastModified[string(nsutils.Entries)], jobInfo.timed, err) }()
	if err != nil {
		return 0, fmt.Errorf("Nightscout connector error: %w", err)
	}

	for _, c := range nightscoutCollections {
		modified := lastModified[string(c.collection)]
		if !changedSince(nsc.lastModified[c.collection], modified) {
			continue
		}
		collectionAdded, err := b.syncNightscoutCollection(ctx, nsc, jobInfo, c.collection, c.limit)
		added += collectionAdded
		if err != nil {
			return added, err
		}
		nsc.lastModified[c.collection] = modified
	}
	// A profile store is used long after it starts, so its newest is read whenever the profiles change, not by date
	if modified := lastModified[string(nsutils.Profile)]; changedSince(nsc.lastModified[nsutils.Profile], modified) {
		profileAdded, err := b.syncNightscoutProfile(ctx, nsc, jobInfo)
		added += profileAdded
		if err != nil {
			return added, err
		}
		nsc.lastModified[nsutils.Profile] = modified
	}
	return added, nil
}

// keepReadOnlyToken swaps a Nightscout credential that can do more than read, as the API secret, for a token that can
// only read, and keeps the token in its place, so the site keeps no admin credential of its Nightscout. A credential
// that cannot be swapped is kept, and synced with.
func (b *ConnectorJobManager) keepReadOnlyToken(ctx context.Context, nsc *nightscoutClient, jobInfo *ConnectorJobInfo) {
	token, err := nsc.ReadOnlyToken(ctx)
	if err != nil {
		slog.WarnContext(ctx, "A Nightscout credential is kept, as it could not be swapped for a read only token", "error", err)
	}
	if token == "" || jobInfo.passwordEnc == nil {
		return
	}
	// The row is changed only if it has the credential still, so one saved since is not replaced
	moved, enc, err := int64(0), "", error(nil)
	if enc, err = b.security.EncryptFor(security.PurposeConnector, jobInfo.SiteID, token); err == nil {
		moved, err = b.controlDB.Queries.MoveConnectorPassword(ctx, controldb.MoveConnectorPasswordParams{New: &enc, SiteID: jobInfo.SiteID, Type: jobInfo.Type, Old: jobInfo.passwordEnc})
	}
	if err != nil {
		slog.ErrorContext(ctx, "A Nightscout credential is kept, as its read only token could not be saved", "error", err)
	}
	if moved == 0 {
		return
	}
	slog.InfoContext(ctx, "A Nightscout credential that could do more than read is swapped for a read only token")
	nsc.token, jobInfo.password = token, token
	nsc.Client = nightscout_client.NewClient(jobInfo.urlOrUsername, token, nightscout_client.ClientOptions{AllowLocalAddresses: b.config.IsDev()})
}

// syncNightscoutProfile copies the newest profile store into the site, returning 1 when it was new
func (b *ConnectorJobManager) syncNightscoutProfile(ctx context.Context, nsc *nightscoutClient, jobInfo *ConnectorJobInfo) (int, error) {
	profile, err := nsc.GetCurrentProfile(ctx)
	if err != nil {
		return 0, fmt.Errorf("Nightscout connector error: %w", err)
	}
	if profile == nil {
		return 0, nil
	}
	// Nightscout's profile editor saves an edit to the same document, so it replaces the copy of it
	return b.createNightscoutDocuments(ctx, jobInfo, nsutils.Profile, []map[string]any{profile}, replaceDocuments)
}

// nightscoutCollections are what a Nightscout connector reads, and at most how many of each one's newest documents
// from the last 20 minutes: a few readings, a meal, its boluses and a loop's SMBs and temp basals, or each uploader's
// statuses. A backfill reads them a page at a time, small enough to stay under the client's response size limit, and
// saves them as backfillSave says.
var nightscoutCollections = []struct {
	collection   nsutils.Collection
	limit        int
	backfillPage int
	backfillSave saveDocuments
}{
	{nsutils.Entries, 3, 500, createDocuments},
	{nsutils.Treatments, 20, 200, createDocuments},
	// An old device status's loop status is of no use, and most of a looping site's DB; its IOB and COB are kept
	{nsutils.Devicestatus, 10, 50, createWithoutStatuses},
}

// syncNightscoutCollection copies a collection's newest documents into the site, returning how many were new
func (b *ConnectorJobManager) syncNightscoutCollection(ctx context.Context, nsc *nightscoutClient, jobInfo *ConnectorJobInfo, collection nsutils.Collection, limit int) (int, error) {
	docs, err := nsc.GetDocuments(ctx, string(collection), time.Now().Add(-20*time.Minute), time.Time{}, limit)
	if err != nil {
		return 0, fmt.Errorf("Nightscout connector error: %w", err)
	}
	return b.createNightscoutDocuments(ctx, jobInfo, collection, docs, createDocuments)
}

// saveDocuments is how createNightscoutDocuments saves the documents it copies
type saveDocuments int

const (
	// createDocuments adds each, unless the site has it already
	createDocuments saveDocuments = iota
	// replaceDocuments replaces the site's copy of a document with an _id, so a change to it is copied too
	replaceDocuments
	// createWithoutStatuses adds each, keeping no loop status or pump of a device report it adds, as a backfill's are old
	createWithoutStatuses
)

// createNightscoutDocuments copies documents into the site, returning how many were new. Documents a site refuses,
// such as a treatment with an eventType it does not know, are skipped and logged once, so they do not fail every sync.
// With replace, a document with an _id replaces the site's copy of it, so a change to it is copied too.
func (b *ConnectorJobManager) createNightscoutDocuments(ctx context.Context, jobInfo *ConnectorJobInfo, collection nsutils.Collection, docs []map[string]any, save saveDocuments) (int, error) {
	// REMOVE WRITE ONLY COLUMNS, which that Nightscout set. Its subject is who saved the document there, not the sync
	// that copies it here, so a replace would be refused as changing it.
	modified := make([]any, len(docs))
	for i, doc := range docs {
		modified[i] = doc["srvModified"]
		delete(doc, "srvCreated")
		delete(doc, "srvModified")
		delete(doc, "modifiedBy")
		delete(doc, "subject")
	}

	collectionStore, ok := b.nightscoutStore.GetStore(collection)
	if !ok {
		return 0, fmt.Errorf("Nightscout: %s collection not found", collection)
	}
	siteContext := jobInfo.Site.siteContext("nightscout_connector")
	// The documents of a sync are one change: they are published once the last is stored
	defer siteContext.HoldModelChanges()()
	added, skipped, reason := 0, 0, ""
	for i, doc := range docs {
		var duplicateFound bool
		var herr *nsutils.HTTPError
		if identifier, _ := doc["_id"].(string); save == replaceDocuments && identifier != "" {
			// The site's copy is kept by its _id. A v3 client, such as AAPS, also gives it an identifier of its own,
			// which would refuse every replace after the first as changing the copy's identifier.
			delete(doc, "identifier")
			var created bool
			_, created, herr = collectionStore.Replace(ctx, siteContext, identifier, doc, true)
			duplicateFound = !created
		} else if changedOnSite(ctx, collectionStore, siteContext, doc, modified[i]) {
			continue
		} else {
			var stored nsutils.Document
			stored, duplicateFound, herr = collectionStore.Create(ctx, siteContext, doc)
			// Only a report it made loses its loop status, not one the site already had
			if herr == nil && !duplicateFound && save == createWithoutStatuses {
				if err := siteContext.SiteDB.Queries().ClearDeviceReportStatuses(ctx, sitedb.ClearDeviceReportStatusesParams{ID: stored.Identifier()}); err != nil {
					return added, fmt.Errorf("Nightscout: Failed to clear a backfilled %s's loop status and pump: %w", collection, err)
				}
			}
		}
		if herr != nil && skipped == 0 {
			recordRefused(ctx, jobInfo, fmt.Errorf("Nightscout: the site refused a %s document: %s", collection, herr.Message), doc)
		}
		if herr != nil && herr.Status < http.StatusInternalServerError {
			skipped, reason = skipped+1, herr.Message
			continue
		}
		if herr != nil {
			return added, fmt.Errorf("Nightscout: Failed to create %s: %w", collection, herr)
		}
		if !duplicateFound {
			added++
		}
	}
	if skipped > 0 {
		b.controlDB.Logs.Log(ctx, &jobInfo.SiteID, db.LogLevelWarn, "skipped Nightscout documents the site refused", map[string]any{"collection": collection, "skipped": skipped, "error": reason})
	}
	if added > 0 {
		slog.InfoContext(ctx, "Added new Nightscout documents for site", "collection", collection, "added", added)
	}
	return added, nil
}

// changedOnSite is whether the site's copy of the document was changed or deleted after the document last changed on
// the Nightscout it was copied from. A create would put the copy back as that Nightscout has it, as a client that
// sends a document again means to. A sync does not: after AAPS's URL is changed to the site's, AAPS ends a temp basal
// or deletes carbs on the site, and the Nightscout still has them as they were. modified is the document's srvModified
// there; without one, only a copy deleted on the site is kept.
func changedOnSite(ctx context.Context, store nscollections.CollectionStore, siteContext *httputils.SiteContext, doc map[string]any, modified any) bool {
	for _, key := range []string{"identifier", "_id"} {
		if identifier, _ := doc[key].(string); identifier != "" {
			stored, herr := store.Get(ctx, siteContext, identifier, nsquery.Query{IncludeDeleted: true})
			if herr != nil || stored == nil {
				return false
			}
			if at, ok := modified.(float64); ok {
				return float64(stored.Modified()) > at
			}
			return stored.Fields(true)["isValid"] == false
		}
	}
	return false
}

// changedSince is whether a collection may have changed since it was last read (0 when it never was).
// A Nightscout that does not say when it changed (0) has it read every sync.
func changedSince(lastRead, modified int64) bool {
	return modified == 0 || lastRead != modified
}
