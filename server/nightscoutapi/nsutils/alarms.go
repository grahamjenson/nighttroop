package nsutils

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"time"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/events"
	"nighttroop.t1d.nz/data/sql/alarmsdb"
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
// it snoozes the identity's alarms in that group up to that level that are alerting now, each snooze machine in one
// transaction, whose events have the alarm checker move the alarms at once, and records the snooze in the logs DB's
// events. An alarm that is not alerting is not snoozed, so one that starts later, as an urgent low after an acked
// high, alerts. It is a write, so within the site's write limit; it is false when over it, or when the site has its
// most snoozes of a day.
func SnoozeAlarms(siteContext *httputils.SiteContext, identityID int64, level alarms.Level, group string, silenceMs int64) bool {
	controlDB, siteID, ctx := siteContext.ControlDB, siteContext.SiteID, context.Background()
	if allowed, _ := httputils.WithinRateLimitAll(siteContext.Config.RateLimiters.SitePOSTLimiter(siteID)); !allowed {
		return false
	}
	silence := min(cmp.Or(time.Duration(max(silenceMs, 0))*time.Millisecond, defaultSilence), alarms.MaxSnooze)
	now := time.Now()
	var names []string
	var snoozed []*alarmsdb.Snooze
	err := controlDB.WriteAlarms(ctx, func(q *alarmsdb.Queries) error {
		rows, err := q.IdentityAlarms(ctx, alarmsdb.IdentityAlarmsParams{SiteID: siteID, IdentityID: identityID})
		if err != nil {
			return err
		}
		alerting := map[alarms.Type]bool{}
		for _, row := range rows {
			alerting[alarms.Type(row.AlarmType)] = row.State == string(alarms.Alerting)
		}
		var types []alarms.Type
		for _, t := range alarms.Types {
			if alerting[t] && t.Level() <= level && AlarmGroup(t) == group {
				types, names = append(types, t), append(names, string(t))
			}
		}
		snoozed, err = db.SnoozeAlarms(ctx, q, siteID, identityID, types, now.UnixMilli(), now.Add(silence).UnixMilli(), alarms.ByNightscout)
		return err
	})
	if errors.Is(err, db.ErrTooManySnoozes) {
		return false
	}
	if err != nil {
		slog.Error("cannot snooze alarms", "error", err)
		return true
	}
	if len(snoozed) == 0 {
		return true
	}
	for _, row := range snoozed {
		siteContext.PublishModelChange(events.Updated, row)
	}
	controlDB.Logs.AlarmSnoozedEvent(ctx, siteID, identityID, names, now.Add(silence).UnixMilli(), "nightscout")
	return true
}
