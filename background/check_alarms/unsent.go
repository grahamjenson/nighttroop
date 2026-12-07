package check_alarms

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/alarmsdb"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/aslog"
)

const (
	// unsentPushAge is how long after its transition a push that was never tried is still sent as the server starts:
	// the shortest time an alarm repeats in, as an older one's alarm has repeated, or repeats at its next check
	unsentPushAge = 5 * time.Minute
	// StopTimeout is the longest Stop waits for the pushes being sent: all a check's pushes have, and time to record them
	StopTimeout = pushTimeout + 5*time.Second
)

// Stop has every later check do nothing, and waits for the pushes being sent, at most timeout, as a push service that
// hangs must not hang the server's stop. A push it does not wait for, or that a check still running then has, stays
// with no push_notification_at, so the next server sends it as it starts (PushUnsent). It is whether all were sent.
func (c *Checker) Stop(timeout time.Duration) bool {
	c.stopLock.Lock()
	c.stopped = true
	c.stopLock.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.pushing.Wait()
	}()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		slog.Error("Stopping the alarm checker: alarm pushes are still being sent, and are sent again at the next start", "timeout", timeout)
		return false
	}
}

// send sends a site's committed pushes, unless the checker stopped: Stop waits for the pushes that started before it,
// and one that starts after it began would not be waited for
func (c *Checker) send(ctx context.Context, siteID string, pushes []db.AlarmPush) {
	c.stopLock.Lock()
	defer c.stopLock.Unlock()
	if c.stopped {
		if len(pushes) > 0 {
			slog.WarnContext(ctx, "The alarm checker stopped, so a site's alarm pushes are sent at the next start", "pushes", len(pushes))
		}
		return
	}
	c.push(ctx, siteID, pushes)
}

// PushUnsent sends the pushes that the server before this one decided and never tried, as it stopped or died between
// the commit of their transitions and their sends. It runs once, as the checker starts. No check runs during it, and
// no check sends the push of a transition it did not write, so no push is sent twice.
func (c *Checker) PushUnsent(ctx context.Context) {
	c.checkLock.Lock()
	defer c.checkLock.Unlock()
	now := c.now().UnixMilli()
	rows, err := c.controlDB.Alarms.Queries.UnsentAlarmPushes(ctx, alarmsdb.UnsentAlarmPushesParams{Since: now - unsentPushAge.Milliseconds()})
	if err != nil {
		slog.ErrorContext(ctx, "cannot find the alarm pushes that were not sent before the server started", "error", err)
		return
	}
	bySite := map[string][]*alarmsdb.AlarmTransition{}
	for _, row := range rows {
		bySite[row.SiteID] = append(bySite[row.SiteID], row)
	}
	for siteID, rows := range bySite {
		ctx := aslog.WithSite(ctx, siteID)
		pushes, err := c.unsentOfSite(ctx, siteID, rows, now)
		if err != nil {
			slog.WarnContext(ctx, "cannot send a site's alarm pushes that were not sent before the server started", "error", err)
		}
		c.send(ctx, siteID, pushes)
	}
}

// unsentOfSite are the pushes of a site's transitions that were never tried and are still true at now, in ms: each is
// of an enabled identity of a live site whose alarms are pushed, is the open transition of its machine, so no later
// one took its place, and its alarm is not snoozed. Each says the site's newest reading, as a check's push does.
func (c *Checker) unsentOfSite(ctx context.Context, siteID string, rows []*alarmsdb.AlarmTransition, now int64) ([]db.AlarmPush, error) {
	siteDB, site, err := c.controlDB.GetSite(ctx, siteID)
	if err != nil {
		return nil, err
	}
	identities, err := c.controlDB.Queries.AllSiteIdentities(ctx, controldb.AllSiteIdentitiesParams{SiteID: siteID})
	if err != nil {
		return nil, err
	}
	// An identity whose rules cannot be asked is not one of the people, and its alarms are not stepped, or pushed
	people, _, _ := c.people(ctx, siteDB, site, identities, now)
	machines, err := db.ReadMachines(ctx, c.controlDB.Alarms.Queries, siteID)
	if err != nil {
		return nil, err
	}
	var pushes []db.AlarmPush
	for _, row := range rows {
		p, t := people[row.IdentityID], alarms.Type(row.AlarmType)
		machine, snooze := machines.Alarms[row.IdentityID][t], machines.Snoozes[row.IdentityID][t]
		var n db.PushNotification
		if !p.push || machine == nil || machine.TransitionID != row.ID || json.Unmarshal([]byte(*row.PushNotificationJson), &n) != nil ||
			pushBodies[alarms.Kind(n.Notification)] == "" || (snooze != nil && snooze.State == string(alarms.Asleep) && snooze.Until > now) {
			continue
		}
		push := db.AlarmPush{TransitionID: row.ID, IdentityID: row.IdentityID, Units: p.units, PushNotification: n,
			Notification: alarms.Notification{Type: t, Kind: alarms.Kind(n.Notification), At: row.OccurredAt}}
		if t != alarms.NoData && t != alarms.DeviceBattery {
			push.ReadingMgdl = p.reading
		}
		pushes = append(pushes, push)
	}
	return pushes, nil
}
