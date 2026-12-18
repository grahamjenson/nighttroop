package check_alarms

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/server/components/site_templ"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/aslog"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/display"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/i18n"
	"nighttroop.t1d.nz/utils/push"
)

const (
	// pushTimeout is how long a push to one registration is sent, and sent again, for: after it, it failed. It is two
	// sends that the push service does not answer (push.DefaultAPNs), and how long the registration's next push waits
	// at most.
	pushTimeout = 20 * time.Second
	// maxSending is the most registrations one check's pushes are sent to at a time: the others wait for one to end
	maxSending = 32
)

// pushWaits are how long a push that failed, and can pass, waits before it is sent again, and again. A push service
// that is busy or failed, or a connection that broke, is most often well again in seconds, and after both the alarm
// is 4 seconds late, far less than its repeat. More sends of one push ask more of a service that is failing.
var pushWaits = []time.Duration{time.Second, 3 * time.Second}

// errPushLimit is an alarm push the site's push limit refuses
var errPushLimit = errors.New("the site's push limit is reached")

// noPhoneErrors are the ids of the messages that tell a site that an alarm's push reached no device
var noPhoneErrors = map[alarms.Kind]string{alarms.Started: "site.alarms.no_phone.started", alarms.Repeated: "site.alarms.no_phone.repeated"}

// pushBodies are the ids of the messages a push says what its alarm did with
var pushBodies = map[alarms.Kind]string{alarms.Started: "site.alarms.push_started", alarms.Repeated: "site.alarms.push_repeated", alarms.Cleared: "site.alarms.push_cleared"}

// turn queues work on a key, a site or a push registration, after the work queued on it before: wait returns when
// that is done, and done ends this work. It is called in the order the work must be done in.
func (c *Checker) turn(key any) (wait func(), done func()) {
	c.pushTurnsLock.Lock()
	defer c.pushTurnsLock.Unlock()
	last, mine := c.pushTurns[key], make(chan struct{})
	c.pushTurns[key] = mine
	wait = func() {
		if last != nil {
			<-last
		}
	}
	return wait, func() {
		c.pushTurnsLock.Lock()
		defer c.pushTurnsLock.Unlock()
		if c.pushTurns[key] == mine {
			delete(c.pushTurns, key)
		}
		close(mine)
	}
}

// errStopping is a push that is not sent as the checker stopped: the runner sends it again, at the next start
var errStopping = errors.New("the alarm checker stopped, so the push is sent at the next start")

// sendPush is the sender of the alarming workflow's push effect: it says the identity's units and the site's newest
// reading, starts the push (push), and is the push's notification and collapse ID, which the push records what it sent
// on once it is done. The people of a check are those it read, and a push of a wait that ended reads them. An identity
// that is disabled or gone, or that turned its alarm pushes off, is not pushed.
func (c *Checker) sendPush(ctx context.Context, e db.WorkflowEffect) (any, error) {
	p, err := db.AlarmPushOf(e)
	if err != nil {
		return nil, err
	}
	people, ok := ctx.Value(peopleKey{}).(map[int64]person)
	if !ok {
		if people, err = c.sitePeople(ctx, e.Of.SiteID); err != nil {
			return nil, err
		}
	}
	person, enabled := people[p.IdentityID]
	if !enabled || !person.push {
		return p.PushNotification, nil
	}
	person.says(&p)
	if !c.send(ctx, e.Of.SiteID, []db.AlarmPush{p}) {
		return nil, errStopping
	}
	return p.PushNotification, nil
}

// sitePeople are the people of a site at now, as a check reads them: none, if the site is not live
func (c *Checker) sitePeople(ctx context.Context, siteID string) (map[int64]person, error) {
	siteDB, site, err := c.controlDB.GetSite(ctx, siteID)
	if err == db.ErrSiteNotFound { //nolint:errorlint
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	identities, err := c.controlDB.Queries.AllSiteIdentities(ctx, controldb.AllSiteIdentitiesParams{SiteID: siteID})
	if err != nil {
		return nil, err
	}
	// An identity whose rules cannot be asked is not one of the people, so it is not pushed, as a check does not step it
	people, _, _ := c.people(ctx, siteDB, site, identities, c.now().UnixMilli())
	return people, nil
}

// push sends a site's committed pushes to their identities' devices, after the check and apart from it, so a slow or
// failing push service delays no check. Each push is recorded on its transition: when it was sent, and what each
// registration was sent. The pushes of a site's checks start in the order of the checks, and a registration is sent
// one push at a time, in that order (turn): an alarm's "cleared" is not sent to a device before its start. Each
// registration is sent to apart from the others, so one that is slow or fails delays no other.
func (c *Checker) push(ctx context.Context, siteID string, pushes []db.AlarmPush) {
	if len(pushes) == 0 {
		return
	}
	wait, done := c.turn(siteID)
	c.pushing.Go(func() {
		defer done()
		// What is sent is recorded after the check's context ends
		ctx := context.WithoutCancel(ctx)
		wait()
		sending := make(chan struct{}, maxSending)
		for _, p := range pushes {
			if err := c.pushAlarm(ctx, sending, siteID, p); err != nil {
				slog.WarnContext(ctx, "A site's alarm push is not sent", "error", err)
			}
		}
	})
}

// pushAlarm starts one push to each app, of those that show alarms, the identity registered and the site can push to,
// each within the alarms' part of the site's push limit, and records on its transition what each was sent, with why it
// was not sent, if it was not. It returns when each has its turn of its registration and a place in sending, not when
// they are sent. A send that fails and can pass (push.RetryError) is sent again after each of the checker's pushWaits,
// within pushTimeout and until the server stops, and spends the push limit once. The alert has its collapse ID, so
// each takes the place of the last on the device: a repeat that of the start, and "cleared" either.
func (c *Checker) pushAlarm(ctx context.Context, sending chan struct{}, siteID string, p db.AlarmPush) error {
	control, alarm := c.controlDB.Queries, string(p.Notification.Type)
	registrations, err := control.SearchPushRegistrations(ctx, controldb.SearchPushRegistrationsParams{SiteID: siteID, IdentityID: &p.IdentityID, Limit: push.MaxRegistrations})
	if err != nil {
		return err
	}
	alert := push.Alert{Title: site_templ.AlarmName(ctx, alarm), CollapseID: p.CollapseID, ExpiresIn: pushExpiresIn(p.Notification),
		Body: i18n.T(ctx, pushBodies[p.Notification.Kind], i18n.Data{"Site": siteID})}
	if p.ReadingMgdl != nil {
		reading := display.Glucose(ctx, p.Units.FromMGDL(*p.ReadingMgdl), &p.Units) + " " + string(p.Units)
		said := i18n.T(ctx, "site.alarms.push_reading", i18n.Data{"Reading": reading})
		if p.ReadingMinutes >= int64(seriesLength/time.Minute) {
			// A reading from before the check's series is at its start, so only that it is older is known
			said = i18n.T(ctx, "site.alarms.push_oldest_reading", i18n.Data{"Reading": reading, "Minutes": p.ReadingMinutes})
		} else if p.ReadingMinutes > 0 {
			said = i18n.T(ctx, "site.alarms.push_old_reading", i18n.Data{"Reading": reading, "Minutes": p.ReadingMinutes})
		}
		alert.Body = said + " " + alert.Body
	}
	// A cleared alarm is not critical, so it does not sound through silent mode
	alert.Critical = p.Notification.Kind != alarms.Cleared && p.Notification.Type.Critical()
	// An alarm that is not critical still shows in a Focus. The app gives the category its Snooze action, which the
	// data tells what to snooze: the device is one of this site's, so it is told only its own site.
	alert.Level, alert.Category = push.TimeSensitive, push.AlarmCategory
	alert.Data = map[string]any{"alarm_type": alarm, "kind": string(p.Notification.Kind), "site": siteID}
	if p.Notification.Kind == alarms.Cleared {
		// "cleared" takes the place of the alarm on the screen, and wakes nobody
		alert.Level = push.Passive
		alert.Title = i18n.T(ctx, "site.alarms.push_cleared_title", i18n.Data{"AlarmName": alert.Title})
	}
	var sent sync.WaitGroup
	// Each send writes its own place in the sends, which has room for all, so none moves
	p.Sends = make([]db.PushSend, 0, len(registrations))
	none := "no_device"
	for _, registration := range registrations {
		if !slices.Contains(consts.AlarmPushApps, registration.App) {
			continue
		}
		credential, err := push.CredentialFor(ctx, control, registration)
		if errors.Is(err, push.ErrNoCredential) {
			none = "no_credential"
			continue
		}
		p.Sends = append(p.Sends, db.PushSend{RegistrationID: registration.ID, App: string(registration.App)})
		send := &p.Sends[len(p.Sends)-1]
		sending <- struct{}{}
		wait, done := c.turn(registration.ID)
		sent.Go(func() {
			defer func() { done(); <-sending }()
			wait()
			attempts := 0
			if err == nil {
				err = errPushLimit
				if allowed, _ := httputils.SiteAlarmPushWithinRateLimit(c.config, siteID); allowed {
					// The time to send it in starts now, after the registration's push before it
					timed, cancel := context.WithTimeout(ctx, pushTimeout)
					defer cancel()
					attempts, err = push.Retry(timed, c.stopping, c.pushWaits, func() error {
						return push.Send(timed, control, c.config.Security, credential, registration, alert)
					})
				}
			}
			if attempts > 1 {
				send.Attempts = attempts
			}
			if err != nil {
				send.Error, send.Reason = err.Error()[:min(len(err.Error()), 256)], whyNot(err)
				slog.WarnContext(ctx, "An alarm is not pushed", "alarm", alarm, "app", registration.App, "attempts", attempts, "error", err)
			}
		})
	}
	c.pushing.Go(func() {
		sent.Wait()
		c.reachedNoPhone(ctx, siteID, &p, none)
		// A "cleared" push with no app to send to was not sent, so it records nothing
		if len(p.Sends) == 0 && p.NoPhone == "" {
			return
		}
		if err := c.controlDB.RecordPush(ctx, p); err != nil {
			slog.WarnContext(ctx, "A site's alarm push is not recorded", "error", err)
		}
	})
	return nil
}

// whyNot is why a send that failed did not reach its device, as the site is told: the site's push limit, the push
// service refused the credential or the device's token, or did not answer, or the push failed before it was sent
func whyNot(err error) string {
	_, credential := errors.AsType[*push.CredentialError](err)
	retry, again := errors.AsType[*push.RetryError](err)
	switch {
	case errors.Is(err, errPushLimit):
		return "limit"
	case credential || (again && retry.NewToken):
		return "credential"
	case again:
		return "service"
	case errors.Is(err, push.ErrTokenGone) || errors.Is(err, push.ErrTokenMismatch) || strings.Contains(err.Error(), "refused the push"):
		return "token"
	}
	return "failed"
}

// reachedNoPhone records on a push why its first send that failed did (p.NotAll) and, on a started or repeated push
// with no send that reached a device, why it reached none (p.NoPhone): none, if it had no registration to send to. It
// then tells the site with an error, one time for a start of the alarm, and again at a repeat only if the reason is
// not that of the last push of that start that reached no device. An identity need not have a phone, so no device
// (no_device) is not an error.
func (c *Checker) reachedNoPhone(ctx context.Context, siteID string, p *db.AlarmPush, none string) {
	reached, failed := false, ""
	for _, send := range p.Sends {
		reached, failed = reached || send.Error == "", cmp.Or(failed, send.Reason)
	}
	if p.NotAll = failed; reached || noPhoneErrors[p.Notification.Kind] == "" {
		return
	}
	p.NoPhone, p.NotAll = cmp.Or(failed, none), ""
	if p.NoPhone == "no_device" {
		return
	}
	alarm, last := string(p.Notification.Type), c.controlDB.LastPushNoPhone(ctx, *p)
	if last.NoPhone == p.NoPhone {
		return
	}
	identity, err := c.controlDB.Queries.GetSiteIdentityByID(ctx, controldb.GetSiteIdentityByIDParams{SiteID: siteID, ID: p.IdentityID})
	if err != nil {
		return
	}
	ctx = aslog.With(ctx, slog.Int64("identity_id", identity.ID), slog.String("identity_name", identity.Name))
	message := i18n.T(ctx, noPhoneErrors[p.Notification.Kind], i18n.Data{"AlarmName": site_templ.AlarmName(ctx, alarm), "Identity": identity.Name, "Reason": site_templ.PushReason(ctx, p.NoPhone)})
	c.controlDB.Logs.AlarmPushError(ctx, siteID, message, db.AlarmPushErrorAttributes{Identity: identity.Name, Alarm: alarm, Reason: p.NoPhone})
}
