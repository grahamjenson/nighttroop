package db

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"nighttroop.t1d.nz/data/retention"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils"
	"nighttroop.t1d.nz/utils/alarms"
)

// What an alarm event is: its alarm was active, or its identity had it snoozed, from when it occurred for its
// duration, or it was pushed to a device. An active alarm with no duration is open: it has not stopped yet.
const (
	AlarmActive  = "alarm"
	AlarmSnoozed = "snoozed"
	AlarmPushed  = "pushed"
)

// AlarmEventKinds are every kind of alarm event. The site DB does not list them, so the code does: an event of
// another kind is not written (RecordAlarmEvent) and not given (AlarmEvents).
var AlarmEventKinds = []string{AlarmActive, AlarmSnoozed, AlarmPushed}

const (
	// maxAlarmDetails is the most bytes of details an alarm event is written with: what its column takes, less room
	// for the cleanup's mark
	maxAlarmDetails = 2000
	// maxAlarmEvents is the most alarm events one read gives
	maxAlarmEvents = 1000
)

// AlarmDetails are the details of an active alarm's event, why it started: its rule as text, and the settings that
// made it true, as the values of the rule's variables. Closed is "cleanup" if the cleanup closed it (CloseAlarmEvents),
// as it was left open: its end is then when the cleanup closed it, not when its alarm stopped.
type AlarmDetails struct {
	Rule   string         `json:"rule"`
	Vars   map[string]any `json:"vars"`
	Closed string         `json:"closed,omitempty"`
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
	// The site DB takes any kind and alarm type, so this, the one writer of them, takes only those the code knows
	if !slices.Contains(AlarmEventKinds, event.Kind) || !slices.Contains(alarms.Types, alarms.Type(event.AlarmType)) {
		return fmt.Errorf("cannot record an alarm event of the unknown kind %q or alarm %q", event.Kind, event.AlarmType)
	}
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

// RecordAlarmSnoozes writes that an identity snoozed each of the alarms from now until until, in ms: one event an
// alarm. A snooze takes the place of the alarm's last one, so one of them that has not ended is first ended now. The
// snooze is made without its event, so one that cannot be written is logged.
func RecordAlarmSnoozes(ctx context.Context, q *sitedb.Queries, identityID int64, types []string, until int64) {
	now := time.Now().UnixMilli()
	for _, alarmType := range types {
		event := sitedb.CreateAlarmEventParams{IdentityID: identityID, AlarmType: alarmType, Kind: AlarmSnoozed, OccurredAt: now, DurationMs: new(max(until-now, 0))}
		err := q.EndAlarmSnoozes(ctx, sitedb.EndAlarmSnoozesParams{At: now, IdentityID: identityID, AlarmType: alarmType})
		if err = errors.Join(err, RecordAlarmEvent(ctx, q, event, nil)); err != nil {
			slog.ErrorContext(ctx, "cannot record alarm snooze", "alarm", alarmType, "error", err)
		}
	}
}

// AlarmEvents are the alarm events that occurred from from up to, not including, to, in ms, of one identity or, with
// none, of the site, the newest first, at most limit of them: those that are rows, and those of the days whose rows
// are deleted, made from the days' cold days as rows are. An event that is both is given once, as its row has it. An
// event belongs to when it started, so an alarm still active that started before from is not one of them.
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
	// A row of a kind the code does not know, as a later version of the server could write, is left out
	events = slices.DeleteFunc(events, func(event *sitedb.AlarmEvent) bool { return !slices.Contains(AlarmEventKinds, event.Kind) })
	cold, err := coldEvents(ctx, q, retention.AlarmEventsKind, from, to, limit, false, func(event map[string]any) bool {
		// A day packaged with kinds no longer written has events that are none of these, which are left out
		return !rows[fmt.Sprint(event["id"])] && (identityID == nil || event["identity_id"] == float64(*identityID)) &&
			slices.Contains(AlarmEventKinds, fmt.Sprint(event["kind"]))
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
// a louder alarm and its snoozes before those of a quieter one (alarms.Types), and a push after them all, as the
// alarm it was for says when it was active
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
// was written after them, but for an open alarm, which stays a row until it is closed. A day that old with a cold day
// does not have all its rows, so it keeps the events its cold day has, and takes its rows over them: an alarm that was
// open in it and is now closed.
func (db *ControlDB) packageAlarmEvents(ctx context.Context, q *sitedb.Queries, since int64, now time.Time) error {
	hot := retention.HotSince(now, min(retention.AlarmEventsHotDays, db.ServerConfig.RetentionHotDays)).UnixMilli()
	days, err := q.AlarmEventDaysWrittenSince(ctx, sitedb.AlarmEventDaysWrittenSinceParams{Since: since, Before: now.UTC().Truncate(24 * time.Hour).UnixMilli()})
	if err != nil {
		return err
	}
	for _, day := range days {
		date := time.UnixMilli(day * dayMs).UTC().Format(time.DateOnly)
		rows, err := q.AlarmEventsOfRange(ctx, sitedb.AlarmEventsOfRangeParams{From: day * dayMs, To: (day + 1) * dayMs, Limit: eventRows})
		if err != nil {
			return err
		}
		events := make([]map[string]any, 0, len(rows))
		for _, row := range slices.Backward(rows) {
			events = append(events, eventOf("alarm_events", row))
		}
		if db.ServerConfig.RetentionDeleteRows && day*dayMs < hot {
			if events, err = withColdAlarmEvents(ctx, q, date, events); err != nil {
				return fmt.Errorf("%s: %w", date, err)
			}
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

// withColdAlarmEvents are a day's alarm events with those its cold day has, if it has one, the oldest first: rows are
// its events that are still rows, each of which takes the place of the cold day's event of its ID
func withColdAlarmEvents(ctx context.Context, q *sitedb.Queries, date string, rows []map[string]any) ([]map[string]any, error) {
	cold, err := q.GetColdDay(ctx, sitedb.GetColdDayParams{Kind: retention.AlarmEventsKind, Date: date})
	if errors.Is(err, sql.ErrNoRows) {
		return rows, nil
	} else if err != nil {
		return nil, err
	}
	_, day, err := retention.ReadEvents(cold.Body)
	if err != nil {
		return nil, err
	}
	events := slices.Clone(rows)
	for _, event := range day.Events {
		if !slices.ContainsFunc(rows, func(row map[string]any) bool { return row["id"] == event["id"] }) {
			events = append(events, event)
		}
	}
	slices.SortStableFunc(events, func(a, b map[string]any) int { return cmp.Compare(EventAt(a), EventAt(b)) })
	return events, nil
}
