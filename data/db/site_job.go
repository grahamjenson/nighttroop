package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils/aslog"

	"nighttroop.t1d.nz/utils/thin"
)

// The site job: package a site's days, thin its device reports, and shrink its DB. The backup job runs it before it
// copies each site.

// PackageSite runs the site job for one site now (see PackageSites), looking at all of it and not only at what was
// written since its last backup: it packages its days, thins its device statuses, and records its new size, which it
// returns. It does nothing the job does not do.
func (db *ControlDB) PackageSite(ctx context.Context, subdomain string) (*int64, error) {
	site := db.sites.get(subdomain)
	if site == nil {
		return nil, fmt.Errorf("site %s is not open", subdomain)
	}
	if err := db.PackageSites(ctx, []*SiteDB{site}, map[string]int64{subdomain: 0}); err != nil {
		return nil, err
	}
	sizeKB := site.EstimatedSizeKB()
	if err := db.Queries.UpdateSiteDateFlags(ctx, controldb.UpdateSiteDateFlagsParams{EstimatedDbSizeKb: sizeKB, ID: subdomain}); err != nil {
		return sizeKB, err
	}
	// Its tables are measured again now, for the page that shows its new size
	return sizeKB, db.RecordSiteTableSizes(ctx, []*SiteDB{site})
}

// PackageSites packages the days of sites and thins their device statuses, as the backup job does before copying each.
// It shrinks a site's DB only when a tenth or more of it is free pages (vacuumFreePart), as after its old rows are
// deleted; with less free, SQLite uses the space again for what comes next. It looks back packageLooksBack, or to when
// a site was last packaged in packagedAt when that is longer ago, 0 for all of it. It thins harder the device reports
// of a site far over its DB size limit. It goes on past a site it cannot package, returning each one's error.
func (db *ControlDB) PackageSites(ctx context.Context, sites []*SiteDB, packagedAt map[string]int64) error {
	limits, err := db.Queries.GetSiteControlSettings(ctx)
	errs := []error{err}
	limitsKB := map[string]int64{}
	for _, limit := range limits {
		limitsKB[limit.ID] = (&controldb.Site{ControlSettingsJson: limit.ControlSettingsJson}).MaxDBSizeKB()
	}
	for _, site := range sites {
		siteCtx := aslog.WithSite(ctx, site.Subdomain)
		since := time.Now().Add(-packageLooksBack).UnixMilli()
		if at, ok := packagedAt[site.Subdomain]; ok {
			since = min(since, at)
		}
		err := db.packageDays(siteCtx, site, since, time.Now())
		if err == nil {
			err = thinSite(siteCtx, site, since)
		}
		if limitKB, ok := limitsKB[site.Subdomain]; ok && err == nil {
			err = db.thinSiteHarder(siteCtx, site, limitKB)
		}
		if err == nil {
			err = vacuumIfMostlyFree(siteCtx, site)
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// hardThinSizeFactor is how many times its DB size limit a site's DB must be for the job to thin it harder, as a site
// can fill its DB on purpose. An honest Loop user grows about 4.4 MB a month after the site job, so takes
// about 7 months to pass it at the default limit of 20 MB.
const hardThinSizeFactor = 1.5

const (
	// hardThinJSONKeptFor is how long a site over hardThinSizeFactor keeps the JSON of its device reports,
	// which matters only while recent
	hardThinJSONKeptFor = 24 * time.Hour
	// hardThinnedBy is who the "Site thinned" event says thinned the site
	hardThinnedBy = "size limit"
)

// vacuumFreePart is the part of a site's DB that must be free pages for the job to shrink it. A shrink writes the whole
// DB again, and a site that stays over its limit changes a few records at each backup, so less than this is left for
// the next writes to fill.
const vacuumFreePart = 0.1

// vacuumIfMostlyFree shrinks site's DB if vacuumFreePart of it or more is free pages
func vacuumIfMostlyFree(ctx context.Context, site *SiteDB) error {
	free, err := site.FreePart(ctx)
	if err != nil || free < vacuumFreePart {
		return err
	}
	return site.Vacuum(ctx)
}

// thinSiteHarder thins the device reports of the site harder while its DB is over hardThinSizeFactor times
// its limit, limitKB: it clears the JSON of those over a day old. It deletes no record: readings, treatments and events are deleted only once their day is packaged (see packageDays). If it
// changed any, it shrinks the DB if enough of it is free, records the new size and logs a "Site thinned" event.
func (db *ControlDB) thinSiteHarder(ctx context.Context, site *SiteDB, limitKB int64) error {
	beforeKB := site.EstimatedSizeKB()
	if beforeKB == nil {
		return nil
	}
	// A DB is measured without its free pages, as a DB left unshrunk keeps them and the next writes fill them
	free, err := site.FreePart(ctx)
	if err != nil || float64(*beforeKB)*(1-free) <= hardThinSizeFactor*float64(limitKB) {
		return err
	}
	started, q := time.Now(), site.Queries()
	cleared, err := q.ClearOldDeviceReportJSON(ctx, sitedb.ClearOldDeviceReportJSONParams{Before: started.Add(-hardThinJSONKeptFor).UnixMilli()})
	if err == nil && cleared > 0 {
		err = vacuumIfMostlyFree(ctx, site)
	}
	if err != nil {
		return fmt.Errorf("cannot thin site %s harder: %w", site.Subdomain, err)
	}
	if cleared == 0 {
		return nil
	}
	afterKB := site.EstimatedSizeKB()
	db.Logs.SiteThinnedEvent(ctx, site.Subdomain, hardThinnedBy, started, beforeKB, afterKB)
	return db.Queries.UpdateSiteDateFlags(ctx, controldb.UpdateSiteDateFlagsParams{EstimatedDbSizeKb: afterKB, ID: site.Subdomain})
}

// packageLooksBack is how far back the job looks for device reports written, or loop statuses turned a day old, to
// clear, as those before were cleared by an earlier run; a day covers a server down for a while
const packageLooksBack = 24 * time.Hour

// DeviceReportsKeptFor is how long a device report is kept at all. Its numbers of each 5 minutes (IOB, COB, the pump's
// reservoir, battery and whether it was suspended, the phone's battery) are in its day's cold days for good; the row
// is for the apps that read the last days of statuses, and for the Device Status page.
const DeviceReportsKeptFor = 7 * 24 * time.Hour

// ThinParams are ThinOldDeviceReports's, for the reports written since since, at now, both in ms, with utils/thin's
// ages and buckets
func ThinParams(since, now int64) sitedb.ThinOldDeviceReportsParams {
	return sitedb.ThinOldDeviceReportsParams{Since: since, Now: now, KeepAllMs: thin.KeepAll.Milliseconds(), BucketMs: thin.Size.Milliseconds()}
}

// thinSite clears the predictions and console logs from each device's loop statuses over a day old, keeps its pump as
// sent only on its newest report with one, thins its reports from before the last hour to one each 5 minutes, and
// deletes those over DeviceReportsKeptFor old, looking at those written since since, 0 for all of them. Then it deletes
// the loop settings no record refers to any more.
func thinSite(ctx context.Context, site *SiteDB, since int64) error {
	now := time.Now()
	if err := site.Queries().ClearOldLoopStatuses(ctx, sitedb.ClearOldLoopStatusesParams{Since: since, Now: now.UnixMilli()}); err != nil {
		return fmt.Errorf("cannot thin site %s: %w", site.Subdomain, err)
	}
	if err := site.Queries().ClearOldPumps(ctx, sitedb.ClearOldPumpsParams{Since: since}); err != nil {
		return fmt.Errorf("cannot thin site %s: %w", site.Subdomain, err)
	}
	if err := site.Queries().ThinOldDeviceReports(ctx, ThinParams(since, now.UnixMilli())); err != nil {
		return fmt.Errorf("cannot thin the device reports of site %s: %w", site.Subdomain, err)
	}
	before := now.Add(-DeviceReportsKeptFor).UnixMilli()
	if _, err := site.Queries().DeleteOldDeviceReports(ctx, sitedb.DeleteOldDeviceReportsParams{Before: before}); err != nil {
		return fmt.Errorf("cannot delete the old device reports of site %s: %w", site.Subdomain, err)
	}
	// The loop settings that the reports just thinned or deleted were the last to refer to
	if _, err := site.Queries().DeleteUnreferencedLoopSettings(ctx); err != nil {
		return fmt.Errorf("cannot delete the unreferenced loop settings of site %s: %w", site.Subdomain, err)
	}
	return nil
}
