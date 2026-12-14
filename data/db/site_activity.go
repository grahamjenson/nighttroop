package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"nighttroop.t1d.nz/data/sql/controldb"
)

// What the control DB records about a site as it is used: when it was last seen and written to, and its abuse score.

// UpdateSiteAndIdentityDateFlags records when the site and identity were last seen and written to, each at most every
// 10 minutes from its own last record, and the site DB's size with its last write. It writes nothing when none is due,
// as each write waits on the control DB's one write lock.
func (db *ControlDB) UpdateSiteAndIdentityDateFlags(ctx context.Context, siteModel *controldb.Site, siteDB *SiteDB, identityModel *controldb.SiteIdentity, updateLastSeen bool, updateLastWrite bool) error {
	now := time.Now().UnixMilli()
	var siteErr, identityErr error
	if lastSeenAt, lastWriteAt := dueDateFlags(now, siteModel.LastSeenAt, siteModel.LastWriteAt, updateLastSeen, updateLastWrite); lastSeenAt != nil || lastWriteAt != nil {
		var estimatedDBSizeKB *int64
		if lastWriteAt != nil {
			estimatedDBSizeKB = siteDB.EstimatedSizeKB()
		}
		siteErr = db.Queries.UpdateSiteDateFlags(ctx, controldb.UpdateSiteDateFlagsParams{
			LastSeenAt:        lastSeenAt,
			LastWriteAt:       lastWriteAt,
			EstimatedDbSizeKb: estimatedDBSizeKB,
			ID:                siteModel.ID,
		})
	}
	if lastSeenAt, lastWriteAt := dueDateFlags(now, identityModel.LastSeenAt, identityModel.LastWriteAt, updateLastSeen, updateLastWrite); lastSeenAt != nil || lastWriteAt != nil {
		identityErr = db.Queries.UpdateSiteIdentityDateFlags(ctx, controldb.UpdateSiteIdentityDateFlagsParams{
			LastSeenAt:  lastSeenAt,
			LastWriteAt: lastWriteAt,
			ID:          identityModel.ID,
		})
	}
	return errors.Join(siteErr, identityErr)
}

// dueDateFlags is now, for each of the last seen and last write to record, when it was never recorded or was last
// recorded over 10 minutes ago, and nil otherwise
func dueDateFlags(now int64, lastSeenAt *int64, lastWriteAt *int64, updateLastSeen bool, updateLastWrite bool) (*int64, *int64) {
	due := func(update bool, last *int64) *int64 {
		if update && (last == nil || now > *last+(10*time.Minute).Milliseconds()) {
			return &now
		}
		return nil
	}
	return due(updateLastSeen, lastSeenAt), due(updateLastWrite, lastWriteAt)
}

// RecordAbuseScores scores each site for abuse, from its DB's size now and its connectors' failures, and keeps the
// scores in one transaction, so the control pages show each site's level without measuring them
func (db *ControlDB) RecordAbuseScores(ctx context.Context, sites []*SiteDB) error {
	limits, err := db.Queries.GetSiteControlSettings(ctx)
	failures, failuresErr := db.Queries.GetSiteConnectorFailures(ctx)
	if err := errors.Join(err, failuresErr); err != nil {
		return fmt.Errorf("cannot score sites for abuse: %w", err)
	}
	signals := map[string]*controldb.AbuseSignals{}
	for _, site := range sites {
		signals[site.Subdomain] = &controldb.AbuseSignals{SizeKB: site.EstimatedSizeKB()}
	}
	for _, limit := range limits {
		if site := signals[limit.ID]; site != nil {
			site.LimitKB = new((&controldb.Site{ControlSettingsJson: limit.ControlSettingsJson}).MaxDBSizeKB())
		}
	}
	for _, failure := range failures {
		if site := signals[failure.SiteID]; site != nil {
			site.ConnectorFailures = failure.ConsecutiveFailedSyncs
		}
	}
	tx, err := db.SQLiteDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("cannot record abuse scores: %w", err)
	}
	defer tx.Rollback()
	q := db.Queries.WithTx(tx)
	for id, site := range signals {
		if err := q.UpdateSiteAbuseScore(ctx, controldb.UpdateSiteAbuseScoreParams{AbuseScore: site.Score(), ID: id}); err != nil {
			return fmt.Errorf("cannot record site %s abuse score: %w", id, err)
		}
	}
	return tx.Commit()
}
