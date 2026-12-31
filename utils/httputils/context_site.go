package httputils

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/events"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/aslog"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/settings"
)

const siteContextKey = "user_context"

type SiteContext struct {
	Config *config.ServerConfig

	ControlDB *db.ControlDB
	SiteDB    *db.SiteDB
	SiteModel *controldb.Site

	IdentityModel *controldb.SiteIdentity
	// byToken is whether IdentityModel signed in with its Nightscout token, not a JWT (SetTokenIdentityInSiteContext)
	byToken bool

	SiteID    string
	IPAddress string

	HTTPAction  HTTPAction
	AcceptType  AcceptType
	ContentType ContentType

	// held are the model changes kept to be published together, while they are held (HoldModelChanges)
	held *[]events.Event

	// settings are the site's settings and the identity's, built once from their rows
	settings *settings.ContextSettings
	// mgdl is whether glucose is always in mg/dL, whatever the identity's or site's units, and mgdlSettings the
	// settings in effect with them
	mgdl         bool
	mgdlSettings *settings.ContextSettings
}

// SetMgdlUnits makes glucose read and written in the context always mg/dL, whatever the identity's or site's units,
// as Nightscout's API has it: its clients read sgv, mbg and targets as mg/dL whatever the units
func SetMgdlUnits(ctx context.Context) context.Context {
	if siteContext := GetSiteContext(ctx); siteContext != nil {
		siteContext.mgdl, siteContext.mgdlSettings = true, nil
	}
	return ctx
}

// MgdlUnitsMiddleware gives every request glucose in mg/dL, as SetMgdlUnits does
func MgdlUnitsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(SetMgdlUnits(r.Context())))
	})
}

func GetSiteContext(ctx context.Context) *SiteContext {
	if ctx == nil {
		return nil
	}
	if userCtx, ok := ctx.Value(siteContextKey).(*SiteContext); ok {
		return userCtx
	}
	return nil
}

////
// SiteDB
////

func CreateSiteContext(ctx context.Context, config *config.ServerConfig, controlDB *db.ControlDB, siteDB *db.SiteDB, siteModel *controldb.Site, siteID string, ipAddress string, httpAction HTTPAction, acceptType AcceptType, contentType ContentType) context.Context {
	siteContext := &SiteContext{}
	siteContext.Config = config
	siteContext.ControlDB = controlDB
	siteContext.SiteDB = siteDB
	siteContext.SiteModel = siteModel
	siteContext.SiteID = siteID
	siteContext.IPAddress = ipAddress
	siteContext.HTTPAction = httpAction
	siteContext.AcceptType = acceptType
	siteContext.ContentType = contentType

	return context.WithValue(ctx, siteContextKey, siteContext)
}

// HotSince is the start of the site's oldest hot day at now, by its control settings, and whether the server deletes
// the rows before it (RETENTION_DELETE_ROWS), so that the days before it are read from cold days
func (s *SiteContext) HotSince(now time.Time) (time.Time, bool) {
	cfg := s.Config
	if cfg == nil && s.ControlDB != nil {
		cfg = s.ControlDB.ServerConfig
	}
	return s.SiteModel.HotSince(now, cfg), cfg != nil && cfg.RetentionDeleteRows
}

// PublishModelChange sends the event of a committed change to one of the site's models, the sitedb row, through the
// server's events
func (s *SiteContext) PublishModelChange(action events.Action, model any) {
	if s.Config == nil || s.Config.Events == nil {
		return
	}
	event := events.ModelChange(s.SiteID, action, model)
	if s.held == nil {
		s.Config.Events.Publish(s.SiteID, event)
	} else if *s.held = append(*s.held, event); len(*s.held) >= consts.MaxBatchRecords {
		s.publishHeld()
	}
}

// HoldModelChanges keeps the model changes of the context from now, and publishes them in their order when the func
// it returns is called. One request or sync that writes many documents, each committed on its own, holds them until
// the last is committed: a subscriber that the first wakes, as the check of the alarms, then reads them all, not the
// first of a backlog of old readings. At most consts.MaxBatchRecords are held, then published, so a long batch does
// not make its subscribers wait for all of it.
func (s *SiteContext) HoldModelChanges() (publish func()) {
	if s.held != nil {
		return func() {} // they are held already, by the caller that publishes them
	}
	s.held = &[]events.Event{}
	return func() {
		s.publishHeld()
		s.held = nil
	}
}

// publishHeld publishes the model changes held, if they are held, and holds none
func (s *SiteContext) publishHeld() {
	if s.held == nil {
		return
	}
	held := *s.held
	*s.held = nil
	for _, event := range held {
		s.Config.Events.Publish(s.SiteID, event)
	}
}

// //
// Action
// //

// //
// IdentityModel
// //
func SetIdentityModelInSiteContext(ctx context.Context, identityModel *controldb.SiteIdentity) context.Context {
	siteContext := GetSiteContext(ctx)
	siteContext.IdentityModel, siteContext.byToken = identityModel, false
	siteContext.settings, siteContext.mgdlSettings = nil, nil
	if identityModel != nil {
		aslog.AddAttrs(ctx, slog.Int64("identity_id", identityModel.ID), slog.String("identity_name", identityModel.Name), slog.String("role", string(identityModel.Role)))
	}
	return context.WithValue(ctx, siteContextKey, siteContext)
}

// SetTokenIdentityInSiteContext is SetIdentityModelInSiteContext for an identity that signed in with its Nightscout
// token (or its SHA1), not a JWT
func SetTokenIdentityInSiteContext(ctx context.Context, identityModel *controldb.SiteIdentity) context.Context {
	ctx = SetIdentityModelInSiteContext(ctx, identityModel)
	GetSiteContext(ctx).byToken = true
	return ctx
}

// IdentityByToken is whether the identity signed in with its Nightscout token, not a JWT. Only a token gets a new JWT,
// as in Nightscout, so a JWT, as a sign in cookie's, ends at its time and cannot make one that lasts longer.
func (sc *SiteContext) IdentityByToken() bool {
	return sc.IdentityModel != nil && sc.byToken
}

// /////
// SETTINGS
// /////

// GetSettings are the request's settings: what the identity has set, what the site has set and the defaults, each
// setting read with its getter. Where glucose is always mg/dL, the identity's units are mg/dL.
func (sc *SiteContext) GetSettings() *settings.ContextSettings {
	if !sc.mgdl {
		return sc.GetOwnSettings()
	}
	if sc.mgdlSettings == nil {
		mgdl := *sc.GetOwnSettings()
		mgdl.SetIdentityUnits(consts.UnitsMGDL)
		sc.mgdlSettings = &mgdl
	}
	return sc.mgdlSettings
}

// GetUnits are the units glucose is read and written in: the settings' units, as GetSettings().GetUnits(). Where
// glucose is always mg/dL, as on every Nightscout API request, they are mg/dL without the settings being read, which
// decodes the site's and the identity's stored settings.
func (sc *SiteContext) GetUnits() consts.Units {
	if sc.mgdl {
		return consts.UnitsMGDL
	}
	return sc.GetOwnSettings().GetUnits()
}

// GetOwnSettings are the settings as the identity and site have them, their own units even where glucose is always
// mg/dL: for showing glucose in those units, and for reading and writing the settings themselves. Without a signed in
// identity, such as for a live update sent to a site's sockets, the site's own settings are in effect.
func (sc *SiteContext) GetOwnSettings() *settings.ContextSettings {
	if sc.settings == nil {
		if sc.SiteModel == nil {
			// Whether each is known, not the models, which hold the backup key's hash and the identity's secrets
			slog.Error("settings unavailable, as the site is not known, so the defaults are used", "site_id", sc.SiteID, "has_identity", sc.IdentityModel != nil)
		}
		sc.settings = settings.NewContextSettings(sc.SiteModel, sc.IdentityModel)
	}
	return sc.settings
}

// GetSiteTimezone is the site's own timezone, or UTC, whatever the identity's
func (sc *SiteContext) GetSiteTimezone() *time.Location {
	return sc.GetOwnSettings().SiteLocation()
}

// GetSiteWeekStartDay is the site's own week start day, monday or sunday, whatever the identity's
func (sc *SiteContext) GetSiteWeekStartDay() string {
	return sc.GetOwnSettings().GetSiteWeekStartDay()
}

// GetSiteRangeMgdl is the site's own glucose range, low and high in mg/dL, whatever the identity's
func (sc *SiteContext) GetSiteRangeMgdl() (low, high int64) {
	return sc.GetOwnSettings().GetSiteRange()
}

// GetSiteIdentity is the enabled identity with the name and role on the site of the request, refusing one for another site
func GetSiteIdentity(ctx context.Context, siteID string, identityName string, role consts.IdentityRole) (*controldb.SiteIdentity, error) {
	siteContext := GetSiteContext(ctx)
	if siteID != siteContext.SiteID {
		return nil, fmt.Errorf("site ID mismatch: expected %s, got %s", siteContext.SiteID, siteID)
	}

	identity, err := siteContext.ControlDB.Queries.GetSiteIdentity(ctx, controldb.GetSiteIdentityParams{
		SiteID: siteID,
		Name:   identityName,
	})
	if err != nil {
		return nil, err
	}

	if !identity.Enabled {
		return nil, fmt.Errorf("identity disabled")
	}

	if consts.IdentityRole(identity.Role) != role {
		return nil, fmt.Errorf("role mismatch")
	}

	return identity, nil
}

// GetJWTSiteIdentity is the site identity a user JWT is for. A JWT issued before the identity's password or TOTP last
// changed is refused, so changing them signs out whoever had the old ones.
func GetJWTSiteIdentity(ctx context.Context, cfg *config.ServerConfig, token string) (*controldb.SiteIdentity, error) {
	subdomain, identityName, role, issuedAtMs, err := cfg.Security.VerifyUserJWTToken(token)
	if err != nil {
		return nil, fmt.Errorf("bad JWT token: %w", err)
	}
	identity, err := GetSiteIdentity(ctx, subdomain, identityName, consts.IdentityRole(role))
	if err != nil {
		slog.WarnContext(ctx, "Bad JWT token cant find identity", "error", err)
		return nil, fmt.Errorf("identity not found: %w", err)
	}
	if err := CheckIssuedAfterCredentialsChanged(identity, issuedAtMs); err != nil {
		return nil, err
	}
	return identity, nil
}

// CheckIssuedAfterCredentialsChanged refuses a JWT issued, in milliseconds, before its site or control identity's
// credentials changed, or in the same millisecond, which can be before the change. A sign in after a change checks its
// password first, which takes longer than that.
func CheckIssuedAfterCredentialsChanged(identity interface{ GetCredentialsChangedAt() int64 }, issuedAtMs int64) error {
	if issuedAtMs <= identity.GetCredentialsChangedAt() {
		return fmt.Errorf("JWT was issued before the identity's credentials changed")
	}
	return nil
}

// IdentityRevoked is whether identity, as it was when it authenticated, has since been deleted, disabled or given
// new credentials. A socket or event stream is not authenticated again on each message, so checks it to stop when a
// request would be refused.
func IdentityRevoked(ctx context.Context, controlDB *db.ControlDB, identity *controldb.SiteIdentity) bool {
	current, err := controlDB.Queries.GetSiteIdentityByID(ctx, controldb.GetSiteIdentityByIDParams{SiteID: identity.SiteID, ID: identity.ID})
	return err != nil || !current.Enabled || current.CredentialsChangedAt != identity.CredentialsChangedAt
}

// RecordAuthClient records the identity authenticating from the request's app and network, for its site's admin to
// see an identity shared by several
func RecordAuthClient(r *http.Request, identity *controldb.SiteIdentity) {
	siteContext := GetSiteContext(r.Context())
	if identity == nil || siteContext == nil || siteContext.Config == nil || siteContext.Config.RecentClients == nil {
		return
	}
	siteContext.Config.RecentClients.Add(AuthClientKey(identity.SiteID, identity.ID), r.UserAgent(), GetIPFromHTTPContext(r.Context()), time.Now())
}

// AuthClientKey is an identity's key in the server's recent clients
func AuthClientKey(siteID string, identityID int64) string {
	return siteID + "/" + strconv.FormatInt(identityID, 10)
}
