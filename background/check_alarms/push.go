package check_alarms

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/server/components/site_templ"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/consts"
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

// alarmPush is a notification of an identity's alarm to push, with when the alarm became active
type alarmPush struct {
	identityID   int64
	notification alarms.Notification
	activeSince  int64
}

// push sends a site's checked notifications to their identities' devices, after the check and apart from it, so a slow
// or failing push service delays no check. A push that fails is logged and recorded, and is not sent again.
// See docs/alarms.md#push
func (c *Checker) push(ctx context.Context, siteID string, pushes []alarmPush) {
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
		siteDB, _, err := c.controlDB.GetSite(ctx, siteID)
		for _, p := range pushes {
			if err == nil && siteDB != nil {
				err = c.pushAlarm(ctx, sending, siteDB.Queries(), siteID, p)
			}
		}
		if err != nil {
			slog.WarnContext(ctx, "A site's alarm pushes are not all sent and recorded", "error", err)
		}
	})
}

// pushAlarm sends one notification to each app, of those that show alarms, the identity registered and the site can
// push to, each within the site's push limit as a test push is, and records each in the site's alarm events, with
// why it was not sent, if it was not. The alert has a collapse ID of the alarm's time active, so each takes the place
// of the last on the device: a repeat that of the start, and "cleared" either.
func (c *Checker) pushAlarm(ctx, sending context.Context, q *sitedb.Queries, siteID string, p alarmPush) error {
	control, alarm := c.controlDB.Queries, string(p.notification.Type)
	registrations, err := control.SearchPushRegistrations(ctx, controldb.SearchPushRegistrationsParams{SiteID: siteID, IdentityID: &p.identityID, Limit: push.MaxRegistrations})
	if err != nil {
		return err
	}
	id := sha256.Sum256(fmt.Appendf(nil, "%s/%d/%s/%d", siteID, p.identityID, alarm, p.activeSince))
	alert := push.Alert{Title: site_templ.AlarmName(ctx, alarm), CollapseID: hex.EncodeToString(id[:16]),
		Body: i18n.T(ctx, pushBodies[p.notification.Kind], i18n.Data{"Site": siteID})}
	if p.notification.Kind == alarms.Cleared {
		alert.Title = i18n.T(ctx, "site.alarms.push_cleared_title", i18n.Data{"AlarmName": alert.Title})
	}
	var errs []error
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
		details := db.AlarmPushedDetails{RegistrationID: registration.ID, App: string(registration.App), Notification: string(p.notification.Kind), CollapseID: alert.CollapseID}
		if err != nil {
			details.Error = err.Error()[:min(len(err.Error()), 256)]
			slog.WarnContext(ctx, "An alarm is not pushed", "alarm", alarm, "app", registration.App, "error", err)
		}
		errs = append(errs, db.RecordAlarmEvent(ctx, q, sitedb.CreateAlarmEventParams{IdentityID: p.identityID, AlarmType: alarm, Kind: db.AlarmPushed, OccurredAt: p.notification.At}, details))
	}
	return errors.Join(errs...)
}
