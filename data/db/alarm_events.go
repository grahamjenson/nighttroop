package db

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"nighttroop.t1d.nz/data/retention"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils"
	"nighttroop.t1d.nz/utils/alarms"
)

// What an alarm event says happened to its alarm: it became active, it stopped being active, its identity snoozed it
// until a time, or it was pushed to a device
const (
	AlarmStarted = "started"
	AlarmCleared = "cleared"
	AlarmSnoozed = "snoozed"
	AlarmPushed  = "pushed"
)

const (
	// maxAlarmDetails is the most bytes of details an alarm event keeps, as its column takes
	maxAlarmDetails = 2048
	// maxAlarmEvents is the most alarm events one read gives
	maxAlarmEvents = 1000
)

// AlarmStartedDetails are the details of a started alarm event, why it started: its rule as text, and the settings
// that made it true, as the values of the rule's variables
type AlarmStartedDetails struct {
	Rule string         `json:"rule"`
	Vars map[string]any `json:"vars"`
}

// AlarmPushedDetails are the details of a pushed alarm event: the push registration it was sent to and its app, never
// its token, what the notification said of the alarm (started, repeated or cleared), the collapse ID that has it
// take the place of the alarm's last one on the device, and why it was not sent, if it was not
type AlarmPushedDetails struct {
	RegistrationID int64  `json:"registration_id"`
	App            string `json:"app"`
	Notification   string `json:"notification"`
	CollapseID     string `json:"collapse_id"`
	Error          string `json:"error,omitempty"`
}

// RecordAlarmEvent writes one thing that happened to an identity's alarm, with a new ID and its details, when it has
// some, as JSON. Details longer than an event keeps are left out, as that it happened matters more than why.
func RecordAlarmEvent(ctx context.Context, q *sitedb.Queries, event sitedb.CreateAlarmEventParams, details any) error {
	event.ID = utils.NextID()
	if details != nil {
		packed, err := json.Marshal(details)
		if err != nil {
			return err
		}
		if len(packed) <= maxAlarmDetails {
			event.DetailsJson = new(string(packed))
		}
	}
	return q.CreateAlarmEvent(ctx, event)
}

// RecordAlarmSnoozes writes that an identity snoozed each of the alarms now, until until in ms: one event an alarm. The
// snooze is made without its event, so one that cannot be written is logged.
func RecordAlarmSnoozes(ctx context.Context, q *sitedb.Queries, identityID int64, types []string, until int64) {
	now := time.Now().UnixMilli()
	for _, alarmType := range types {
		event := sitedb.CreateAlarmEventParams{IdentityID: identityID, AlarmType: alarmType, Kind: AlarmSnoozed, UntilAt: &until, OccurredAt: now}
		if err := RecordAlarmEvent(ctx, q, event, nil); err != nil {
			slog.ErrorContext(ctx, "cannot record alarm snooze", "alarm", alarmType, "error", err)
		}
	}
}

// AlarmEvents are the alarm events that occurred from from up to, not including, to, in ms, of one identity or, with
// none, of the site, the newest first, at most limit of them: those that are rows, and those of the days whose rows
// are deleted, made from the days' cold days as rows are. An event that is both is given once.
func AlarmEvents(ctx context.Context, q *sitedb.Queries, from, to int64, identityID *int64, limit int) ([]*sitedb.AlarmEvent, error) {
	limit = min(limit, maxAlarmEvents)
	events, err := q.AlarmEventsOfRange(ctx, sitedb.AlarmEventsOfRangeParams{From: from, To: to, IdentityID: identityID, Limit: int64(limit)})
	if err != nil {
		return nil, err
	}
	rows := map[string]bool{}
	for _, event := range events {
		rows[event.ID] = true
	}
	cold, err := coldEvents(ctx, q, retention.AlarmEventsKind, from, to, limit, false, func(event map[string]any) bool {
		return !rows[fmt.Sprint(event["id"])] && (identityID == nil || event["identity_id"] == float64(*identityID))
	})
	if err != nil {
		return nil, err
	}
	for _, event := range cold {
		row := &sitedb.AlarmEvent{}
		RowOf("alarm_events", event, row)
		events = append(events, row)
	}
	slices.SortStableFunc(events, func(a, b *sitedb.AlarmEvent) int { return int(b.OccurredAt - a.OccurredAt) })
	return events[:min(len(events), limit)], nil
}

// alarmEventPriority is how important an alarm event is when a day has more than its cold day holds, the most first:
// what happened to a louder alarm before that to a quieter one (alarms.Types), and a push after them all, as the
// alarm it was for says it started
func alarmEventPriority(event map[string]any) int {
	if event["kind"] == AlarmPushed {
		return len(alarms.Types)
	}
	return slices.Index(alarms.Types, alarms.Type(fmt.Sprint(event["alarm_type"])))
}

// packageAlarmEvents writes the alarm events of each UTC day that ended and had one written since since, in ms, into
// the day's own cold day (retention.AlarmEventsKind), the oldest first, so they take no room from what a person did
// that day. Of a day with more than a cold day holds, the most important are kept (alarmEventPriority). When the
// server deletes rows, it then deletes those older than their hot days (retention.AlarmEventsHotDays) whose cold day
// was written after them. A day that old with a cold day is not packaged again, as its rows are not all there.
func (db *ControlDB) packageAlarmEvents(ctx context.Context, q *sitedb.Queries, since int64, now time.Time) error {
	hot := retention.HotSince(now, min(retention.AlarmEventsHotDays, db.ServerConfig.RetentionHotDays)).UnixMilli()
	days, err := q.AlarmEventDaysWrittenSince(ctx, sitedb.AlarmEventDaysWrittenSinceParams{Since: since, Before: now.UTC().Truncate(24 * time.Hour).UnixMilli()})
	if err != nil {
		return err
	}
	for _, day := range days {
		date := time.UnixMilli(day * dayMs).UTC().Format(time.DateOnly)
		if db.ServerConfig.RetentionDeleteRows && day*dayMs < hot {
			if _, err := q.GetColdDay(ctx, sitedb.GetColdDayParams{Kind: retention.AlarmEventsKind, Date: date}); err == nil {
				continue
			}
		}
		rows, err := q.AlarmEventsOfRange(ctx, sitedb.AlarmEventsOfRangeParams{From: day * dayMs, To: (day + 1) * dayMs, Limit: eventRows})
		if err != nil {
			return err
		}
		events := make([]map[string]any, 0, len(rows))
		for _, row := range slices.Backward(rows) {
			events = append(events, eventOf("alarm_events", row))
		}
		packed, kept, err := fitEvents(nil, events, alarmEventPriority)
		if err != nil {
			return fmt.Errorf("%s: %w", date, err)
		}
		if dropped := len(events) - len(kept); dropped > 0 {
			slog.WarnContext(ctx, "A day has more alarm events than a cold day holds, so the least important are not kept", "date", date, "events", len(events), "dropped", dropped)
		}
		if _, read, err := retention.ReadEvents(packed); err != nil || len(read.Events) != len(kept) {
			return fmt.Errorf("%s: the packaged alarm events do not read back as they were written: %v", date, err)
		}
		if err := upsertColdDay(ctx, q, retention.AlarmEventsKind, date, packed); err != nil {
			return err
		}
	}
	if !db.ServerConfig.RetentionDeleteRows {
		return nil
	}
	_, err = q.DeletePackagedAlarmEvents(ctx, sitedb.DeletePackagedAlarmEventsParams{Before: hot})
	return err
}
