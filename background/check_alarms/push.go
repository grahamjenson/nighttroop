package check_alarms

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/server/components/site_templ"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/display"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/i18n"
	"nighttroop.t1d.nz/utils/push"
)

// pushTimeout is how long one check's pushes wait for the site's earlier ones and are sent for: the rest are failed
const pushTimeout = 20 * time.Second

// errPushLimit is an alarm push the site's push limit refuses
var errPushLimit = errors.New("the site's push limit is reached")

// pushBodies are the ids of the messages a push says what its alarm did with
var pushBodies = map[alarms.Kind]string{alarms.Started: "site.alarms.push_started", alarms.Repeated: "site.alarms.push_repeated", alarms.Cleared: "site.alarms.push_cleared"}

// push sends a site's committed pushes to their identities' devices, after the check and apart from it, so a slow or
// failing push service delays no check. Each push is recorded on its transition: when it was sent, and what each
// registration was sent. A push that fails is logged and recorded, and is not sent again.
func (c *Checker) push(ctx context.Context, siteID string, pushes []db.AlarmPush) {
	if len(pushes) == 0 {
		return
	}
	c.pushing.Go(func() {
		// What is sent is recorded after the check's context ends, and only the sends end at the timeout
		ctx := context.WithoutCancel(ctx)
		sending, cancel := context.WithTimeout(ctx, pushTimeout)
		defer cancel()
		// A site's pushes are sent in the order of its checks, so an alarm's "cleared" is not sent before its start
		lock, _ := c.pushLocks.LoadOrStore(siteID, &sync.Mutex{})
		lock.(*sync.Mutex).Lock()
		defer lock.(*sync.Mutex).Unlock()
		var err error
		for _, p := range pushes {
			if err == nil {
				err = c.pushAlarm(ctx, sending, siteID, p)
			}
		}
		if err != nil {
			slog.WarnContext(ctx, "A site's alarm pushes are not all sent and recorded", "error", err)
		}
	})
}

// pushAlarm sends one push to each app, of those that show alarms, the identity registered and the site can push to,
// each within the site's push limit as a test push is, and records on its transition what each was sent, with why it
// was not sent, if it was not. The alert has its collapse ID, so each takes the place of the last on the device: a
// repeat that of the start, and "cleared" either.
func (c *Checker) pushAlarm(ctx, sending context.Context, siteID string, p db.AlarmPush) error {
	control, alarm := c.controlDB.Queries, string(p.Notification.Type)
	registrations, err := control.SearchPushRegistrations(ctx, controldb.SearchPushRegistrationsParams{SiteID: siteID, IdentityID: &p.IdentityID, Limit: push.MaxRegistrations})
	if err != nil {
		return err
	}
	alert := push.Alert{Title: site_templ.AlarmName(ctx, alarm), CollapseID: p.CollapseID, ExpiresIn: pushExpiresIn(p.Notification),
		Body: i18n.T(ctx, pushBodies[p.Notification.Kind], i18n.Data{"Site": siteID})}
	if p.ReadingMgdl != nil {
		reading := display.Glucose(ctx, p.Units.FromMGDL(*p.ReadingMgdl), &p.Units) + " " + string(p.Units)
		alert.Body = i18n.T(ctx, "site.alarms.push_reading", i18n.Data{"Reading": reading}) + " " + alert.Body
	}
	// A cleared alarm is not critical, so it does not sound through silent mode
	alert.Critical = p.Notification.Kind != alarms.Cleared && p.Notification.Type.Critical()
	if p.Notification.Kind == alarms.Cleared {
		alert.Title = i18n.T(ctx, "site.alarms.push_cleared_title", i18n.Data{"AlarmName": alert.Title})
	}
	for _, registration := range registrations {
		if !slices.Contains(consts.AlarmPushApps, registration.App) {
			continue
		}
		credential, err := push.CredentialFor(ctx, control, registration)
		if errors.Is(err, push.ErrNoCredential) {
			continue
		}
		if err == nil {
			err = errPushLimit
			if allowed, _ := httputils.SiteTestPushWithinRateLimit(c.config, siteID); allowed {
				err = push.Send(sending, control, c.config.Security, credential, registration, alert)
			}
		}
		send := db.PushSend{RegistrationID: registration.ID, App: string(registration.App)}
		if err != nil {
			send.Error = err.Error()[:min(len(err.Error()), 256)]
			slog.WarnContext(ctx, "An alarm is not pushed", "alarm", alarm, "app", registration.App, "error", err)
		}
		p.Sends = append(p.Sends, send)
	}
	// A push with no app to send to was not sent, so it records nothing
	if len(p.Sends) == 0 {
		return nil
	}
	return db.RecordPush(ctx, c.controlDB.Alarms.Queries, siteID, p, c.now().UnixMilli())
}
