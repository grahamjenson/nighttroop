package connectors

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/server/nightscoutapi/nsutils"
	"nighttroop.t1d.nz/utils/backfilling"
	"nighttroop.t1d.nz/utils/consts"
	utilerrors "nighttroop.t1d.nz/utils/errors"
)

// A backfill fetches a connector's records from before the site's oldest glucose reading. It is a backfill workflow
// (utils/backfilling): a source has one open at a time, the workflow runner sends it, and each is recorded on the source
// and as an event, so one that backfills too much can be slowed or blocked.

const (
	// backfillTimeout is how long a backfill fetches, under the time the workflow runner gives it, so it then has time to
	// keep how it went
	backfillTimeout = 50 * time.Second
	// maxBackfillPages caps the Nightscout requests one backfill makes
	maxBackfillPages = 200
	// dexcomBackfillMinutes is as far back as Dexcom Share has readings
	dexcomBackfillMinutes = 24 * 60
	// libreBackfillMinutes is as far back as the LibreLinkUp graph goes
	libreBackfillMinutes = 12 * 60
	// recentBackfillDays are the last days a backfill fetches again, to fill gaps the site missed, as while it was down
	// for a deploy
	recentBackfillDays = 2
	// deviceStatusBackfillAge is as old as a device status a backfill copies: an older one's IOB and COB are of little
	// use, and they are most of a site's DB
	deviceStatusBackfillAge = 30 * 24 * time.Hour
)

// BackfillParams is when, in ms, a backfill fetches records from and up to, and the recent days it fetches again
type BackfillParams = backfilling.Range

// eachRange fetches each of the backfill's ranges, adding up the records it added, until one fails
func eachRange(backfill BackfillParams, fetch func(from, to time.Time) (int, error)) (int, error) {
	added := 0
	for _, r := range backfill.Ranges() {
		records, err := fetch(r[0], r[1])
		if added += records; err != nil {
			return added, err
		}
	}
	return added, nil
}

// BackfillRange is what a backfill of the source would fetch now: from midnight, in the site's location, backfillDays
// before the day of the site's oldest glucose reading, or of now when it has none, up to that reading, so the site's
// data starts at the start of a day, and the recentBackfillDays up to now again, to fill gaps, joined into one range
// when they meet. Dexcom only has the last 24 hours and Libre the last 12, so their backfills fetch those.
func BackfillRange(ctx context.Context, siteDB *db.SiteDB, connectorType consts.ConnectorType, backfillDays int, location *time.Location) (BackfillParams, error) {
	now := time.Now().UnixMilli()
	switch connectorType {
	case consts.ConnectorTypeDexcom:
		return BackfillParams{From: now - dexcomBackfillMinutes*time.Minute.Milliseconds(), To: now}, nil
	case consts.ConnectorTypeLibre:
		return BackfillParams{From: now - libreBackfillMinutes*time.Minute.Milliseconds(), To: now}, nil
	}
	oldest, err := siteDB.Queries().OldestGlucoseReadingAt(ctx)
	if err != nil {
		return BackfillParams{}, err
	}
	if oldest == 0 {
		oldest = now
	}
	year, month, day := time.UnixMilli(oldest).In(location).Date()
	backfill := BackfillParams{From: time.Date(year, month, day-backfillDays, 0, 0, 0, 0, location).UnixMilli(), To: oldest}
	if recent := now - recentBackfillDays*24*time.Hour.Milliseconds(); recent <= oldest {
		backfill.To = now
	} else {
		backfill.RecentFrom, backfill.RecentTo = recent, now
	}
	return backfill, nil
}

// sendBackfill is the backfill workflow's effect: it runs the backfill of the effect's range of its connector
func (b *ConnectorJobManager) sendBackfill(ctx context.Context, e db.WorkflowEffect) (any, error) {
	var backfill BackfillParams
	if err := json.Unmarshal(e.Payload, &backfill); err != nil {
		return nil, &db.EffectError{Permanent: true, Err: fmt.Errorf("a backfill's range is not JSON: %w", err)}
	}
	return nil, b.RunConnector(ctx, ConnectorJobParams{SiteID: e.Of.SiteID, Type: consts.ConnectorType(e.Of.Subject), Backfill: &backfill})
}

// backfill runs a backfill, recording how long it took, how many records it added and why it stopped early,
// if it did, on the source and as an event
func (b *ConnectorJobManager) backfill(jobInfo *ConnectorJobInfo, backfill BackfillParams) error {
	started := time.Now()
	ctx, cancel := context.WithTimeout(jobInfo.ctx, backfillTimeout)
	defer cancel()

	records, err := 0, fmt.Errorf("%s cannot be backfilled", jobInfo.Type)
	switch jobInfo.Type {
	case consts.ConnectorTypeNightscout:
		records, err = eachRange(backfill, func(from, to time.Time) (int, error) { return b.backfillNightscout(ctx, jobInfo, from, to) })
	case consts.ConnectorTypeDexcom:
		records, err = copyDexcomEGVs(ctx, jobInfo, dexcomBackfillMinutes)
	case consts.ConnectorTypeLibre:
		records, err = b.copyLibreReadings(ctx, jobInfo)
	case consts.ConnectorTypeVirtual:
		records, err = eachRange(backfill, func(from, to time.Time) (int, error) { return b.backfillVirtual(ctx, jobInfo, from, to) })
	}

	// Recorded with the sync's own context, as a backfill that ran out of time has none left
	recordCtx := jobInfo.ctx
	var message *string
	if err != nil {
		truncated := utilerrors.Truncate(err.Error())
		message = &truncated
		b.controlDB.Logs.ConnectorError(recordCtx, jobInfo.SiteID, jobInfo.Type, err)
	}
	b.controlDB.Logs.ConnectorBackfilledEvent(recordCtx, jobInfo.SiteID, jobInfo.Type, started, backfill.From, backfill.To, records, err)
	durationMs, added := time.Since(started).Milliseconds(), int64(records)
	err = b.controlDB.Queries.FinishConnectorBackfill(recordCtx, controldb.FinishConnectorBackfillParams{DurationMs: &durationMs, Records: &added, Error: message, Type: jobInfo.Type, SiteID: jobInfo.SiteID})
	b.publishConnector(jobInfo.SiteID, jobInfo.Type)
	return err
}

// backfillNightscout copies each collection's documents dated from from to to, newest first a page at a time, but no
// device statuses older than deviceStatusBackfillAge. It copies the entries last: the next backfill starts before the
// site's oldest reading, so one that fails before then is fetched again, and one that fails in the entries is fetched
// again from the oldest it copied. It copies each of the statuses, though the site job's thinning keeps
// only some: the site job packages their IOB, COB, reservoir and batteries each 5 minutes before it thins them, and a
// backfilled status has no loop status or pump as sent, so it is small.
func (b *ConnectorJobManager) backfillNightscout(ctx context.Context, jobInfo *ConnectorJobInfo, rangeFrom, to time.Time) (int, error) {
	nsc := b.nightscoutClientFor(jobInfo)
	nsc.Lock()
	defer nsc.Unlock()

	added, pages, statusCutoff := 0, 0, time.Now().Add(-deviceStatusBackfillAge)
	for _, c := range slices.Backward(nightscoutCollections) {
		from := rangeFrom
		if c.collection == nsutils.Devicestatus && from.Before(statusCutoff) {
			from = statusCutoff
		}
		if !from.Before(to) {
			continue
		}
		before := to.UnixMilli()
		for {
			if pages++; pages > maxBackfillPages {
				return added, fmt.Errorf("Nightscout backfill stopped after %d pages", maxBackfillPages)
			}
			docs, err := nsc.GetDocuments(ctx, string(c.collection), from, time.UnixMilli(before), c.backfillPage)
			if err != nil {
				return added, fmt.Errorf("NightscoutBackfill Error: %w", err)
			}
			oldest, full := oldestDate(docs, before), len(docs) == c.backfillPage
			// A Nightscout server can return a device status dated before the range, as its date is not what it filters on
			if c.collection == nsutils.Devicestatus {
				docs = slices.DeleteFunc(docs, func(doc map[string]any) bool {
					return oldestDate([]map[string]any{doc}, before) < statusCutoff.UnixMilli()
				})
			}
			created, err := b.createNightscoutDocuments(ctx, jobInfo, c.collection, docs, c.backfillSave)
			added += created
			if err != nil {
				return added, err
			}
			// A page reaching back before from has all the range, and the next would ask for documents dated after from
			// and before its oldest, which none are and which a Nightscout server can search until the backfill times out
			if !full || oldest < from.UnixMilli() {
				break
			}
			// The next page includes the oldest date, so documents sharing it are not missed, unless the whole page had it
			before = min(oldest, before-1)
		}
	}
	return added, nil
}

// oldestDate is the oldest date of the documents, or before when none is older
func oldestDate(docs []map[string]any, before int64) int64 {
	oldest := before
	for _, doc := range docs {
		if date, ok := doc["date"].(float64); ok {
			oldest = min(oldest, int64(date))
		}
	}
	return oldest
}

// backfillVirtual writes the virtual source's documents from from to to into the site
func (b *ConnectorJobManager) backfillVirtual(ctx context.Context, jobInfo *ConnectorJobInfo, from, to time.Time) (int, error) {
	return writeVirtualDocuments(ctx, b.nightscoutStore, jobInfo.Site.siteContext(virtualIdentity), virtualBackfillDocuments(from, to))
}
