package nsutils

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"time"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/httputils"
)

// defaultSilence is how long an ack without a silence time snoozes for, Nightscout's shortest choice
const defaultSilence = 30 * time.Minute

// AlarmGroup is Nightscout's group for an alarm: Time Ago for no data, and default for the glucose alarms
func AlarmGroup(t alarms.Type) string {
	if t == alarms.NoData {
		return "Time Ago"
	}
	return "default"
}

// SnoozeAlarms is Nightscout's ack of a level, group and silence time in milliseconds, over Socket.IO or the v1 API:
// it snoozes the identity's alarms in that group up to that level that are alerting now, through the identity's
// alarming workflow, which moves the alarms at once and tells the pages, and records the snooze in the logs DB's
// events. An alarm that is not alerting is not snoozed, so one that starts later, as an urgent low after an acked
// high, alerts. An ack of an urgent alarm snoozes for at most sitemodels.UrgentSnoozeMinutes, as the site's Snooze
// button does: a follower's token is shared, so a longer ack would silence the urgent low for every follower. It is a
// write, so within the site's write limit; it is false when over it, or when the site has its most snoozes of a day.
func SnoozeAlarms(siteContext *httputils.SiteContext, identityID int64, level alarms.Level, group string, silenceMs int64) bool {
	controlDB, siteID, ctx := siteContext.ControlDB, siteContext.SiteID, context.Background()
	if allowed, _ := httputils.WithinRateLimitAll(siteContext.Config.RateLimiters.SitePOSTLimiter(siteID)); !allowed {
		return false
	}
	silence := min(cmp.Or(time.Duration(max(silenceMs, 0))*time.Millisecond, defaultSilence), alarms.MaxSnooze)
	now := time.Now()
	found, err := controlDB.IdentityAlarms(ctx, siteID, identityID, false, now.UnixMilli())
	if err != nil {
		slog.Error("cannot snooze alarms", "error", err)
		return true
	}
	var types []alarms.Type
	for _, alarm := range found {
		if t := alarm.Type; alarm.State.Heard() && t.Level() <= level && AlarmGroup(t) == group {
			types = append(types, t)
			if t.Level() == alarms.Urgent {
				silence = min(silence, sitemodels.UrgentSnoozeMinutes*time.Minute)
			}
		}
	}
	if len(types) == 0 {
		return true
	}
	// Only those that still alert as the workflow reads the snooze are snoozed, and logged
	err = controlDB.SnoozeAlarms(ctx, siteID, identityID, types, now.UnixMilli(), now.Add(silence).UnixMilli(), alarms.ByNightscout, true)
	if errors.Is(err, db.ErrTooManySnoozes) {
		return false
	} else if err != nil {
		slog.Error("cannot snooze alarms", "error", err)
	}
	return true
}
