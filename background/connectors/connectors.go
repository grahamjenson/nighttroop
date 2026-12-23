package connectors

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"log/slog"
	"time"

	"nighttroop.t1d.nz/clients/dexcom_client"
	"nighttroop.t1d.nz/data/events"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/errors"
)

// This is a background job runner that loops over users and syncs some data (initially just entries) from Nighscout and/or Dexcom.
//
// The big problem is the user defines their own nightscout URL.
// If the user is malicious, they could intend to slow down Nighttroop or DDOS another site.
//
// They could slow down Nighttroop by:
// 1. having it point at Nighttroop (syncing to itself)
// 1. Pointing at a server that takes a long time to respond or never responds
// 1. Pointing to a server that sometimes responds and sometimes doesn't, causing timeouts and retries
// 1. Returning more legit data than requested and causing massive times spent processing data
//
// They could DDOS another site by:
// 1. pointing many users at the same site.
// 1. pointing at an expencive call on another site causing issues there
// 1. Pointing to different sumdomains of a DNS they control that points to the same server (e.g. a.example.com, b.example.com, c.example.com all point to the same server)
//
// To deal with these issues:
// 1. Cant point URL at Nighttroop (or any subdomain of Nighttroop), or at any Nighttroop server under a domain of NIGHTTROOP_DOMAINS
// 2. If a users sync is failing decrease the rate at which they sync, and turn off one whose first sync fails
//    (utils/syncing)
// 3. A site saves (creates or updates) its connectors only as often as SITE_UPDATE_CONNECTORS_PER_MINUTE allows, and
//    sites are only made as fast as SITE_CREATE_* allows. Nothing yet stops many sites syncing from the same source; see TODOs.md
// 4. Agressive timeouts for jobs as well as logging
// 5. Blocked hostnames and private networks are never synced from (httputils.IsNightscoutURLBlocked)
// 6. We only sync sites that were seen in the last day (sendSync).
// 7. We slow down syncing of users that don't actually get new data (count writes to the DB)

// Dexcom is easier, but if say the dexcom servers are down we might encounter lots of timeouts, which we should detect quickly and slow down all syncing.

// syncTimeout is all the time a Nightscout, Dexcom or Libre connector has, from its first request to its last write. A slow
// or down source fails fast and is tried again later.
const syncTimeout = 10 * time.Second

// Background Jobs

/////////////
// Actual ConnectorJob Work
//////////////

func (b *ConnectorJobManager) SyncUserData(jobInfo *ConnectorJobInfo) error {
	var err error
	added := 0

	startTime := time.Now()

	switch consts.ConnectorType(jobInfo.Type) {
	case consts.ConnectorTypeNightscout:
		added, err = b.syncNightscout(jobInfo)
	case consts.ConnectorTypeDexcom:
		added, err = b.syncDexcom(jobInfo)
	case consts.ConnectorTypeLibre:
		added, err = b.syncLibre(jobInfo)
	case consts.ConnectorTypeVirtual:
		added, err = b.syncVirtual(jobInfo)
	default:
		// The control DB takes any type, so one the code does not know is an error, not a sync of nothing
		err = fmt.Errorf("unknown connector type %q", jobInfo.Type)
	}
	elapsedTimeMS := time.Since(startTime).Milliseconds()

	if err != nil {
		// A source refusing its login is its owner's to fix on the Connectors page, which shows the error, not the server's
		level := slog.LevelError
		if stderrors.Is(err, dexcom_client.ErrLoginRefused) {
			level = slog.LevelWarn
		}
		slog.Log(jobInfo.ctx, level, "error syncing user data", "error", err)
		b.recordSyncFailure(jobInfo, err, elapsedTimeMS)
		return err
	}

	slog.InfoContext(jobInfo.ctx, "finished sync", "elapsed_time_ms", elapsedTimeMS)
	if added > 0 {
		b.controlDB.Logs.ConnectorRecordsAddedEvent(jobInfo.ctx, jobInfo.SiteID, jobInfo.Type, added)
	}
	records := int64(added)
	updateError := b.controlDB.Queries.UpdateConnectorReportsSuccess(jobInfo.ctx, controldb.UpdateConnectorReportsSuccessParams{
		Records:   &records,
		Interval:  orNil(jobInfo.ask.Interval),
		ElapsedMs: &elapsedTimeMS,
		Type:      jobInfo.Type,
		SiteID:    jobInfo.SiteID,
	})
	if updateError != nil {
		slog.ErrorContext(jobInfo.ctx, "error updating connector report with success", "error", updateError)
		return updateError
	}
	b.publishConnector(jobInfo.SiteID, jobInfo.Type)

	return nil
}

// publishConnector says a site's connector has new stats or errors, so its Connectors page shows them as they
// change. Only its type is sent: the page reads the source again.
func (b *ConnectorJobManager) publishConnector(siteID string, sourceType consts.ConnectorType) {
	if b.config != nil && b.config.Events != nil {
		b.config.Events.Publish(siteID, events.ModelChange(siteID, events.Updated, &sitemodels.Connector{Type: sourceType}))
	}
}

// recordRefused records a record a sync could not read, or the site refused, with the record, as an error of the
// site's connector, to debug it by. It is logged and sent to Sentry with only its fields' names and types, as its
// values are health data and notes. A sync records only its first, so one bad kind of record cannot fill the errors.
func recordRefused(ctx context.Context, jobInfo *ConnectorJobInfo, err error, record any) {
	jobInfo.Site.ControlDB.Logs.ConnectorRecordError(ctx, jobInfo.SiteID, jobInfo.Type, err, record)
	slog.ErrorContext(ctx, "A connector's record was refused", "error", err, "connector_type", jobInfo.Type, "record_fields", recordFields(record))
}

// recordFields is the type of each field of a record as JSON, by its name, without its value; nil when it is not a
// JSON object
func recordFields(record any) map[string]string {
	raw, _ := json.Marshal(record)
	var fields map[string]any
	if json.Unmarshal(raw, &fields) != nil {
		return nil
	}
	types := make(map[string]string, len(fields))
	for name, value := range fields {
		types[name] = fmt.Sprintf("%T", value)
	}
	return types
}

// orNil is a wait the sync's workflow set, or none to keep the row's
func orNil(seconds int64) *int64 {
	if seconds == 0 {
		return nil
	}
	return &seconds
}

// recordSyncFailure stores the failure, with the wait and whether it turns the source off as its workflow decided, and
// in the logs DB's errors. The workflow logs that it turned the source off, as it moves (db.logConnectorSyncMoves). The message is truncated first: an oversized one would fail the row's CHECK.
func (b *ConnectorJobManager) recordSyncFailure(jobInfo *ConnectorJobInfo, err error, elapsedTimeMS int64) {
	b.controlDB.Logs.ConnectorError(jobInfo.ctx, jobInfo.SiteID, jobInfo.Type, err)
	errMsg := errors.Truncate(err.Error())
	if jobInfo.ask.TurnOff {
		errMsg = "The first sync failed, so syncing has been turned off. Check the details and save to try again. " + errMsg
	}
	updateError := b.controlDB.Queries.UpdateConnectorReportsFailure(jobInfo.ctx, controldb.UpdateConnectorReportsFailureParams{
		ErrorMessages: errors.ErrorList{errMsg},
		TurnOff:       jobInfo.ask.TurnOff,
		Interval:      orNil(jobInfo.ask.Backoff),
		ElapsedMs:     &elapsedTimeMS,
		Type:          jobInfo.Type,
		SiteID:        jobInfo.SiteID,
	})
	if updateError != nil {
		slog.ErrorContext(jobInfo.ctx, "error updating connector report with failure", "error", updateError)
	}
	b.publishConnector(jobInfo.SiteID, jobInfo.Type)
}
