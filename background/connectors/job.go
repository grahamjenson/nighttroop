package connectors

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	lru "github.com/hashicorp/golang-lru/v2"

	"nighttroop.t1d.nz/background/cron"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/events"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/server/nightscoutapi"
	"nighttroop.t1d.nz/utils/aslog"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/consts"
	nterrors "nighttroop.t1d.nz/utils/errors"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/security"
	"nighttroop.t1d.nz/utils/syncing"
)

// The connector sync workflow (utils/syncing) decides when each connector syncs, and the workflow runner sends each
// sync here (sendSync)
type ConnectorJobManager struct {
	controlDB *db.ControlDB
	security  *security.SecurityConfig
	// config is the server's, whose events a sync's writes are published to
	config *config.ServerConfig

	// ConnectorIntervalInSeconds is how often the Nightscout connectors whose next entry is due are synced
	ConnectorIntervalInSeconds int

	// For Nightscout API
	nightscoutStore *nightscoutapi.NightTroopAPIStore

	// Each site's Nightscout client, kept between syncs, the least recently used dropped once there are too many
	nightscoutClientsLock sync.Mutex
	nightscoutClients     *lru.Cache[string, *nightscoutClient]

	// Each site's LibreLinkUp client, kept between syncs like the Nightscout clients
	libreClientsLock sync.Mutex
	libreClients     *lru.Cache[string, *libreClient]
}

// maxNightscoutClients is how many sites' Nightscout clients are kept, about 1KB each, so memory stays bounded however
// many sites sync; a site whose client is dropped logs in again, and reads every collection, on its next sync
const maxNightscoutClients = 10_000

type ConnectorJobParams struct {
	SiteID string
	Type   consts.ConnectorType
	// Backfill is set for a backfill rather than a sync
	Backfill *BackfillParams `json:",omitempty"`
	// Ask is the connector sync workflow's sync: what the row keeps after it, and whether it is timed, as a Nightscout
	// entry is due. With none, the sync keeps the row's wait, and a failure does not turn the connector off.
	Ask *syncing.Ask `json:",omitempty"`
}

type ConnectorJobInfo struct {
	SiteID string
	Type   consts.ConnectorType
	// Site is the site the source syncs into
	Site          *ConnectorSite
	urlOrUsername string
	password      string
	// passwordEnc is the password as the row keeps it, so a swap of it does not replace one saved since
	passwordEnc *string
	// region is as stored: a Dexcom region, or one of consts.LibreRegions
	region string
	// firstSync is true until a sync has worked since the source was saved
	firstSync bool
	// timed is a sync as a Nightscout entry is due, on top of the usual schedule
	timed bool
	// ask is what the row keeps after the sync, as the connector sync workflow decides it
	ask syncing.Ask
	// ctx logs the job, the site and the sync's type. It is never cancelled, as a first sync stopped part way would be
	// a failure that turns syncing off.
	ctx context.Context
}

// ConnectorSite is the site a sync writes its records into
type ConnectorSite struct {
	SiteModel *controldb.Site
	SiteDB    *db.SiteDB
	ControlDB *db.ControlDB
	// Config is the server's, so a sync's writes are published to the server's events, as the site's own are
	Config *config.ServerConfig
}

// published sends the model change of a row a sync created directly, as a write through the site would
func (s *ConnectorSite) published(row any) {
	if s.Config != nil && s.Config.Events != nil {
		s.Config.Events.Publish(s.SiteModel.ID, events.ModelChange(s.SiteModel.ID, events.Created, row))
	}
}

// siteContext is what a sync writes to the site through the Nightscout collections as, the identity naming the sync
func (s *ConnectorSite) siteContext(identityName string) *httputils.SiteContext {
	return &httputils.SiteContext{
		SiteID:        s.SiteModel.ID,
		IdentityModel: &controldb.SiteIdentity{Name: identityName},
		ControlDB:     s.ControlDB,
		SiteDB:        s.SiteDB,
		SiteModel:     s.SiteModel,
		HTTPAction:    httputils.HTTPActionWrite,
		Config:        s.Config,
	}
}

func SetupConnectorJobManager(config *config.ServerConfig, controlDB *db.ControlDB) *ConnectorJobManager {
	// It only fails for a size under 1
	nightscoutClients, _ := lru.New[string, *nightscoutClient](maxNightscoutClients)
	libreClients, _ := lru.New[string, *libreClient](maxNightscoutClients)

	jobs := &ConnectorJobManager{
		controlDB:                  controlDB,
		security:                   config.Security,
		config:                     config,
		ConnectorIntervalInSeconds: config.ConnectorIntervalInSeconds,
		nightscoutStore:            nightscoutapi.NewNightTroopAPIStore(),
		nightscoutClients:          nightscoutClients,
		libreClients:               libreClients,
	}
	// The workflow runner sends each backfill and each sync here
	controlDB.ConnectorEffects.Backfill = jobs.sendBackfill
	controlDB.ConnectorEffects.Sync = jobs.sendSync

	return jobs
}

// sendSync is the connector sync workflow's effect: it syncs the connector of the effect as its syncing.Ask says, if
// the site was seen in the last day, and is how it went. It is an error only if the sync did not run.
func (b *ConnectorJobManager) sendSync(ctx context.Context, e db.WorkflowEffect) (any, error) {
	var ask syncing.Ask
	if err := json.Unmarshal(e.Payload, &ask); err != nil {
		return nil, &db.EffectError{Permanent: true, Err: fmt.Errorf("a sync's ask is not JSON: %w", err)}
	}
	site, err := b.controlDB.Queries.GetSite(ctx, controldb.GetSiteParams{ID: e.Of.SiteID})
	switch {
	case errors.Is(err, sql.ErrNoRows) || err == nil && site.DeletedAt != nil:
		return syncing.Result{Sync: ask.Sync, Outcome: syncing.Gone}, nil
	case err != nil:
		return nil, err
	case site.LastSeenAt == nil || *site.LastSeenAt < time.Now().Add(-24*time.Hour).UnixMilli():
		// Only a site someone uses is synced
		return syncing.Result{Sync: ask.Sync, Outcome: syncing.Skipped, Why: syncing.Unseen}, nil
	}
	result, err := b.runConnector(ctx, ConnectorJobParams{SiteID: e.Of.SiteID, Type: consts.ConnectorType(e.Of.Subject), Ask: &ask})
	if result.Outcome == "" {
		return nil, err
	}
	result.Sync = ask.Sync
	return result, nil
}

// RunConnector runs one sync, or a backfill, of a site's connector now, recording the result on the source
func (b *ConnectorJobManager) RunConnector(ctx context.Context, connectorJob ConnectorJobParams) error {
	_, err := b.runConnector(ctx, connectorJob)
	return err
}

// runConnector is RunConnector, and is how a sync went, with no outcome for a backfill, or a sync that did not run
func (b *ConnectorJobManager) runConnector(ctx context.Context, connectorJob ConnectorJobParams) (syncing.Result, error) {
	ctx = aslog.With(aslog.WithSite(ctx, connectorJob.SiteID), slog.String("connector_type", string(connectorJob.Type)))
	connector, err := b.controlDB.Queries.GetConnector(ctx, controldb.GetConnectorParams{
		SiteID: connectorJob.SiteID,
		Type:   connectorJob.Type,
	})
	if errors.Is(err, sql.ErrNoRows) || err == nil && connector == nil {
		slog.WarnContext(ctx, "A connector that is gone is not synced")
		return syncing.Result{Outcome: syncing.Gone}, nil
	} else if err != nil {
		slog.ErrorContext(ctx, "Error getting user connectors", "error", err)
		return syncing.Result{}, err
	}
	if connector.Type == consts.ConnectorTypeVirtual && !b.config.VirtualConnectorAllowed() {
		slog.WarnContext(ctx, "The virtual source is not synced on a production server")
		return syncing.Result{Outcome: syncing.Gone}, nil
	}
	// A sync of a connector its row has off, as it was removed, does nothing, so its workflow turns off as well
	if connectorJob.Backfill == nil && !connector.Enabled {
		return syncing.Result{Outcome: syncing.Off}, nil
	}

	site, err := b.connectorSite(ctx, connector.SiteID)
	if errors.Is(err, db.ErrSiteNotFound) || err == nil && site == nil {
		slog.ErrorContext(ctx, "No site found for connector")
		return syncing.Result{Outcome: syncing.Gone}, nil
	} else if errors.Is(err, db.ErrSiteUnavailable) {
		return syncing.Result{Outcome: syncing.Skipped, Why: syncing.Refused}, nil
	} else if err != nil {
		slog.ErrorContext(ctx, "Error getting the site for connector", "error", err)
		return syncing.Result{}, err
	}

	// Nothing is synced into a site far over its storage, or while the server's disk is nearly full, as the site's own
	// writes are refused
	if refused := httputils.SiteWriteRefused(&httputils.SiteContext{ControlDB: b.controlDB, SiteModel: site.SiteModel, SiteDB: site.SiteDB}); refused != "" {
		slog.WarnContext(ctx, "A connector is not synced, as its site's writes are refused", "why", refused)
		return syncing.Result{Outcome: syncing.Skipped, Why: syncing.Refused}, nil
	}

	jobInfo := &ConnectorJobInfo{
		SiteID:    connectorJob.SiteID,
		Type:      connectorJob.Type,
		Site:      site,
		firstSync: connector.FirstSuccessfulSyncTime == nil,
		ctx:       context.WithoutCancel(ctx),
	}
	if connectorJob.Ask != nil {
		jobInfo.ask, jobInfo.timed = *connectorJob.Ask, connectorJob.Ask.Timed
	}
	username, password, region, err := b.getUsernamePasswordRegion(connector)
	if err != nil {
		slog.ErrorContext(ctx, "Error getting username, password, and region", "error", err)
		if connectorJob.Backfill != nil {
			b.controlDB.Logs.ConnectorError(ctx, connectorJob.SiteID, connectorJob.Type, err)
			return syncing.Result{}, nil
		}
		b.recordSyncFailure(jobInfo, err, 0)
		return failedSync(err), nil
	}
	jobInfo.urlOrUsername, jobInfo.password, jobInfo.region, jobInfo.passwordEnc = username, password, region, connector.PasswordEnc

	// No sync goes over its limit, so a Nightscout many sites sync from, or a fault in scheduling, is never synced too
	// often. One refused records nothing, and its workflow tries again soon. A backfill is not limited here:
	// its site's backfill limit was spent when it was asked for (SiteBackfillLimiter).
	if connectorJob.Backfill == nil && !b.config.RateLimiters.ConnectorSyncLimiter(syncLimitKey(connector, username)).Allow() {
		slog.DebugContext(ctx, "A connector sync is over its rate limit, so waits for a later run")
		return syncing.Result{Outcome: syncing.Skipped, Why: syncing.Limited}, nil
	}

	if connectorJob.Backfill != nil {
		return syncing.Result{}, b.backfill(jobInfo, *connectorJob.Backfill)
	}
	if err := b.SyncUserData(jobInfo); err != nil {
		return failedSync(err), err
	}
	return syncing.Result{Outcome: syncing.Worked}, nil
}

// failedSync is the result of a sync that failed, with why, cut short, as its workflow's record keeps it
func failedSync(err error) syncing.Result {
	return syncing.Result{Outcome: syncing.Failed, Why: nterrors.Truncate(err.Error())}
}

// syncLimitKey is what a connector's syncs are limited by: its Nightscout's host, as many sites can sync from one, or
// else the connector itself
func syncLimitKey(connector *controldb.SiteConnector, urlOrUsername string) string {
	if connector.Type == consts.ConnectorTypeNightscout {
		return "nightscout " + nightscoutHost(urlOrUsername)
	}
	return string(connector.Type) + " " + connector.SiteID
}

func (b *ConnectorJobManager) getUsernamePasswordRegion(connector *controldb.SiteConnector) (string, string, string, error) {
	if connector == nil {
		return "", "", "", fmt.Errorf("connector is nil")
	}
	if connector.Type == consts.ConnectorTypeVirtual {
		return "virtual_username", "virtual_password", "", nil
	}

	encUrlOrUserName := connector.UrlOrUsernameEnc
	encPassword := connector.PasswordEnc
	region := ""
	if encUrlOrUserName == nil || encPassword == nil {
		return "", "", "", fmt.Errorf("encrypted username or password is nil")
	}
	if connector.Region != nil {
		region = *connector.Region
	}

	unencUsername, err := b.security.DecryptFor(security.PurposeConnector, connector.SiteID, *encUrlOrUserName)
	if err != nil {
		return "", "", "", fmt.Errorf("error decrypting username: %w", err)
	}
	unencPassword, err := b.security.DecryptFor(security.PurposeConnector, connector.SiteID, *encPassword)
	if err != nil {
		return "", "", "", fmt.Errorf("error decrypting password: %w", err)
	}
	return unencUsername, unencPassword, region, nil
}

// connectorSite is the site a connector writes into, or nil when it has gone
func (b *ConnectorJobManager) connectorSite(ctx context.Context, siteID string) (*ConnectorSite, error) {
	siteDB, siteModel, err := b.controlDB.GetSite(ctx, siteID)
	if err != nil {
		slog.ErrorContext(ctx, "Cannot find the site for connector", "error", err)
		return nil, err
	}
	if siteModel == nil || siteDB == nil {
		return nil, nil
	}

	return &ConnectorSite{
		SiteDB:    siteDB,
		SiteModel: siteModel,
		ControlDB: b.controlDB,
		Config:    b.config,
	}, nil
}

// SetupCron starts a sync workflow of each connector that is on and has none, and syncs each Nightscout connector
// whose next entry is due, every ConnectorIntervalInSeconds
func (b *ConnectorJobManager) SetupCron(c cron.CronScheduler) {
	if started, err := b.controlDB.StartConnectorSyncs(context.Background()); err != nil {
		slog.Error("Cannot start the sync workflows of the connectors that are on", "error", err)
	} else if started > 0 {
		slog.Info("Started the sync workflows of connectors that had none", "connectors", started)
	}
	c.AddFunc("ConnectorEntriesDue", fmt.Sprintf("@every %ds", b.ConnectorIntervalInSeconds), func(ctx context.Context) error {
		var errs []error
		for _, siteID := range b.entriesDue(time.Now()) {
			errs = append(errs, b.controlDB.ConnectorEntryDue(ctx, siteID, consts.ConnectorTypeNightscout))
		}
		return errors.Join(errs...)
	})
}
