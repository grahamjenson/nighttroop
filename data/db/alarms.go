package db

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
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

// The alarm and snooze machines of a site's identities (docs/alarms.md), in the site DB: each machine's row
// (alarms, snoozes) and each state it was in (alarm_transitions, snooze_transitions). A transition is written in one
// transaction with its machine's row: it closes the machine's open transition and opens its new one.

const (
	// maxTransitionJSON is the most bytes of JSON a transition is written with: what its column takes
	maxTransitionJSON = 2048
	// maxTransitions is the most transitions one read gives
	maxTransitions = 1000
)

// AlarmDetails are the details of an alarm's transition to an active state from inactive: its rule as text, and the
// settings that made it true, as the values of the rule's variables
type AlarmDetails struct {
	Rule string         `json:"rule"`
	Vars map[string]any `json:"vars"`
}

// PushNotification is what a transition pushes, as its push_notification_json has it: the notification (started,
// repeated or cleared) and the collapse ID that has it take the place of the alarm's last one on a device, then what
// each push registration was sent
type PushNotification struct {
	Notification string     `json:"notification"`
	CollapseID   string     `json:"collapse_id"`
	Sends        []PushSend `json:"sends,omitempty"`
}

// PushSend is one push registration that a transition's push was sent to and its app, never its token, and why it
// was not sent, if it was not
type PushSend struct {
	RegistrationID int64  `json:"registration_id"`
	App            string `json:"app"`
	Error          string `json:"error,omitempty"`
}

// AlarmPush is a push that a written transition sends once it is committed
type AlarmPush struct {
	TransitionID string
	IdentityID   int64
	Notification alarms.Notification
	PushNotification
}

// CollapseID is 32 hex characters of the site, the identity, the alarm and when it became active, so each push of an
// alarm from its start to its clear has the same one
func CollapseID(siteID string, identityID int64, t alarms.Type, activeSince int64) string {
	id := sha256.Sum256(fmt.Appendf(nil, "%s/%d/%s/%d", siteID, identityID, t, activeSince))
	return hex.EncodeToString(id[:16])
}

// Machines are the rows of a site's machines, by identity and type
type Machines struct {
	Alarms  map[int64]map[alarms.Type]*sitedb.Alarm
	Snoozes map[int64]map[alarms.Type]*sitedb.Snooze
}

// ReadMachines reads every machine of a site, in q's transaction. A row of an alarm type the code does not know, as a
// later version of the server could write, is left out.
func ReadMachines(ctx context.Context, q *sitedb.Queries) (Machines, error) {
	m := Machines{Alarms: map[int64]map[alarms.Type]*sitedb.Alarm{}, Snoozes: map[int64]map[alarms.Type]*sitedb.Snooze{}}
	alarmRows, err := q.SiteAlarms(ctx)
	if err != nil {
		return m, err
	}
	snoozeRows, err := q.SiteSnoozes(ctx)
	if err != nil {
		return m, err
	}
	for _, row := range alarmRows {
		if slices.Contains(alarms.Types, alarms.Type(row.AlarmType)) {
			put(m.Alarms, row.IdentityID, alarms.Type(row.AlarmType), row)
		}
	}
	for _, row := range snoozeRows {
		if slices.Contains(alarms.Types, alarms.Type(row.AlarmType)) {
			put(m.Snoozes, row.IdentityID, alarms.Type(row.AlarmType), row)
		}
	}
	return m, nil
}

func put[R any](rows map[int64]map[alarms.Type]*R, identityID int64, t alarms.Type, row *R) {
	if rows[identityID] == nil {
		rows[identityID] = map[alarms.Type]*R{}
	}
	rows[identityID][t] = row
}

// Of are an identity's machines, as alarms.Step takes them
func (m Machines) Of(identityID int64) alarms.Machines {
	of := alarms.Machines{Alarms: map[alarms.Type]alarms.AlarmMachine{}, Snoozes: map[alarms.Type]alarms.SnoozeMachine{}}
	for t, row := range m.Alarms[identityID] {
		of.Alarms[t] = alarms.AlarmMachine{State: alarms.State(row.State), Since: row.Since, ActiveSince: row.ActiveSince, NotifiedAt: row.NotifiedAt}
	}
	for t, row := range m.Snoozes[identityID] {
		of.Snoozes[t] = alarms.SnoozeMachine{State: alarms.SnoozeState(row.State), Since: row.Since, Until: row.Until}
	}
	return of
}

// WriteStep writes an identity's step in q's transaction: for each transition, it closes the machine's open
// transition, opens the new one, and keeps the machine's row. A transition of an alarm from inactive has the alarm's
// rule and settings, and one that pushes has its notification. It is the alarm rows written, and the pushes to send
// once committed.
func WriteStep(ctx context.Context, q *sitedb.Queries, siteID string, identityID int64, rows Machines, r alarms.Result) ([]*sitedb.Alarm, []AlarmPush, error) {
	for _, tr := range r.SnoozeTransitions {
		var until *int64
		if tr.To == alarms.Asleep {
			until = &tr.Until
		}
		row := &sitedb.Snooze{IdentityID: identityID, AlarmType: string(tr.Type), State: string(tr.To), TransitionID: utils.NextID(), Since: tr.At, Until: tr.Until}
		err := writeSnooze(ctx, q, rows.Snoozes[identityID][tr.Type], row, sitedb.CreateSnoozeTransitionParams{ID: row.TransitionID, IdentityID: identityID,
			AlarmType: row.AlarmType, State: row.State, Reason: string(tr.Reason), Until: until, OccurredAt: tr.At})
		if err != nil {
			return nil, nil, err
		}
	}
	var written []*sitedb.Alarm
	var pushes []AlarmPush
	for _, tr := range r.AlarmTransitions {
		last, machine := rows.Alarms[identityID][tr.Type], r.Machines.Alarms[tr.Type]
		row := &sitedb.Alarm{IdentityID: identityID, AlarmType: string(tr.Type), State: string(tr.To), TransitionID: utils.NextID(),
			Since: machine.Since, ActiveSince: machine.ActiveSince, NotifiedAt: machine.NotifiedAt}
		create := sitedb.CreateAlarmTransitionParams{ID: row.TransitionID, IdentityID: identityID, AlarmType: row.AlarmType, State: row.State,
			Reason: string(tr.Reason), OccurredAt: tr.At}
		if tr.From == alarms.Inactive && tr.Alarm != nil {
			create.DetailsJson = asJSON(AlarmDetails{Rule: tr.Alarm.Rule().String(), Vars: tr.Alarm.Vars()})
		}
		if tr.Push != nil {
			// A cleared alarm is no longer active, so its collapse ID is of when it was
			since := machine.ActiveSince
			if last != nil && tr.Push.Kind == alarms.Cleared {
				since = last.ActiveSince
			}
			push := AlarmPush{TransitionID: row.TransitionID, IdentityID: identityID, Notification: *tr.Push,
				PushNotification: PushNotification{Notification: string(tr.Push.Kind), CollapseID: CollapseID(siteID, identityID, tr.Type, since)}}
			create.PushNotificationJson = asJSON(push.PushNotification)
			pushes = append(pushes, push)
		}
		if last != nil {
			if _, err := q.EndAlarmTransition(ctx, sitedb.EndAlarmTransitionParams{ID: last.TransitionID, EndedAt: tr.At}); err != nil {
				return nil, nil, err
			}
		}
		if err := errors.Join(q.CreateAlarmTransition(ctx, create), q.UpsertAlarm(ctx, sitedb.UpsertAlarmParams(*row))); err != nil {
			return nil, nil, err
		}
		written = append(written, row)
	}
	return written, pushes, nil
}

// writeSnooze closes a snooze machine's open transition, opens its new one and keeps its row
func writeSnooze(ctx context.Context, q *sitedb.Queries, last, row *sitedb.Snooze, create sitedb.CreateSnoozeTransitionParams) error {
	if last != nil {
		if _, err := q.EndSnoozeTransition(ctx, sitedb.EndSnoozeTransitionParams{ID: last.TransitionID, EndedAt: create.OccurredAt}); err != nil {
			return err
		}
	}
	return errors.Join(q.CreateSnoozeTransition(ctx, create), q.UpsertSnooze(ctx, sitedb.UpsertSnoozeParams(*row)))
}

// asJSON is a value as JSON, or nil when it is longer than a transition keeps, as that a transition happened matters
// more than why
func asJSON(value any) *string {
	packed, err := json.Marshal(value)
	if err != nil || len(packed) > maxTransitionJSON {
		return nil
	}
	return new(string(packed))
}

// SnoozeAlarms snoozes an identity's alarms of types from now until until, in ms, by reason (alarms.BySite or
// alarms.ByNightscout), in q's transaction, which must be a write's, so the snoozes it reads are not changed before it
// commits. Each snooze machine goes to snoozed, and the checker then moves the alarms. It is the snoozes written, to
// publish once committed.
func SnoozeAlarms(ctx context.Context, q *sitedb.Queries, identityID int64, types []alarms.Type, now, until int64, reason alarms.Reason) ([]*sitedb.Snooze, error) {
	rows, err := q.IdentitySnoozes(ctx, sitedb.IdentitySnoozesParams{IdentityID: identityID})
	if err != nil {
		return nil, err
	}
	m := Machines{Snoozes: map[int64]map[alarms.Type]*sitedb.Snooze{}}
	for _, row := range rows {
		put(m.Snoozes, identityID, alarms.Type(row.AlarmType), row)
	}
	var written []*sitedb.Snooze
	for _, t := range types {
		machine, tr, err := m.Of(identityID).Snooze(t, now, until, reason)
		if err != nil {
			return nil, err
		}
		row := &sitedb.Snooze{IdentityID: identityID, AlarmType: string(t), State: string(machine.State), TransitionID: utils.NextID(), Since: machine.Since, Until: machine.Until}
		if err := writeSnooze(ctx, q, m.Snoozes[identityID][t], row, sitedb.CreateSnoozeTransitionParams{ID: row.TransitionID, IdentityID: identityID,
			AlarmType: row.AlarmType, State: row.State, Reason: string(tr.Reason), Until: &tr.Until, OccurredAt: tr.At}); err != nil {
			return nil, err
		}
		written = append(written, row)
	}
	return written, nil
}

// RecordPush writes what a transition's push sent, and when
func RecordPush(ctx context.Context, q *sitedb.Queries, push AlarmPush, at int64) error {
	// The sends that do not fit are left out, the newest first, as the first say what the push was
	for len(push.Sends) > 0 && asJSON(push.PushNotification) == nil {
		push.Sends = push.Sends[:len(push.Sends)-1]
	}
	return q.PushedAlarmTransition(ctx, sitedb.PushedAlarmTransitionParams{ID: push.TransitionID, PushNotificationAt: &at, PushNotificationJson: asJSON(push.PushNotification)})
}

// Write runs write in one write transaction of the site DB, and commits it if write returns no error
func (s *SiteDB) Write(ctx context.Context, write func(q *sitedb.Queries) error) error {
	tx, err := s.SQLiteDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := write(s.QueriesWithTx(tx)); err != nil {
		return err
	}
	return tx.Commit()
}

// IdentityAlarm is one of an identity's alarms as its banner shows it: its state, and when its snooze ends, if it is
// snoozed
type IdentityAlarm struct {
	IdentityID   int64
	Type         alarms.Type
	State        alarms.State
	SnoozedUntil *int64
}

// GetIdentityID is the identity whose alarm it is, so its events stream sends it only to that identity
func (a IdentityAlarm) GetIdentityID() int64 { return a.IdentityID }

// IdentityAlarms are an identity's alarms that are not inactive and, with snoozed, those snoozed at now that are, the
// most urgent first, as alarms.Types orders them
func IdentityAlarms(ctx context.Context, q *sitedb.Queries, identityID int64, snoozed bool, now int64) ([]*IdentityAlarm, error) {
	alarmRows, err := q.IdentityAlarms(ctx, sitedb.IdentityAlarmsParams{IdentityID: identityID})
	if err != nil {
		return nil, err
	}
	snoozeRows, err := q.IdentitySnoozes(ctx, sitedb.IdentitySnoozesParams{IdentityID: identityID})
	if err != nil {
		return nil, err
	}
	var found []*IdentityAlarm
	for _, t := range alarms.Types {
		a := &IdentityAlarm{IdentityID: identityID, Type: t, State: alarms.Inactive}
		if i := slices.IndexFunc(alarmRows, func(row *sitedb.Alarm) bool { return row.AlarmType == string(t) }); i >= 0 {
			a.State = alarms.State(alarmRows[i].State)
		}
		if i := slices.IndexFunc(snoozeRows, func(row *sitedb.Snooze) bool { return row.AlarmType == string(t) }); i >= 0 &&
			snoozeRows[i].State == string(alarms.Asleep) && snoozeRows[i].Until > now {
			a.SnoozedUntil = &snoozeRows[i].Until
		}
		if a.State != alarms.Inactive || (snoozed && a.SnoozedUntil != nil) {
			found = append(found, a)
		}
	}
	return found, nil
}

// AlarmTransitions are the alarm transitions that occurred from from up to, not including, to, in ms, of one identity
// or, with none, of the site, the newest first, at most limit of them: the rows, and those of the days whose rows are
// deleted, from their cold days. One that is both is given once, as its row has it. A transition is of when it
// occurred, so a state still open that started before from is not one of them.
func AlarmTransitions(ctx context.Context, q *sitedb.Queries, from, to int64, identityID *int64, limit int) ([]*sitedb.AlarmTransition, error) {
	limit = min(limit, maxTransitions)
	rows, err := q.AlarmTransitionsOfRange(ctx, sitedb.AlarmTransitionsOfRangeParams{From: from, To: to, IdentityID: identityID, Limit: int64(limit)})
	if err != nil {
		return nil, err
	}
	return withCold(ctx, q, retention.AlarmTransitionsKind, rows, from, to, identityID, limit,
		func(row *sitedb.AlarmTransition) string { return row.ID }, func(row *sitedb.AlarmTransition) int64 { return row.OccurredAt })
}

// SnoozeTransitions are the snooze transitions, as AlarmTransitions are the alarm ones
func SnoozeTransitions(ctx context.Context, q *sitedb.Queries, from, to int64, identityID *int64, limit int) ([]*sitedb.SnoozeTransition, error) {
	limit = min(limit, maxTransitions)
	rows, err := q.SnoozeTransitionsOfRange(ctx, sitedb.SnoozeTransitionsOfRangeParams{From: from, To: to, IdentityID: identityID, Limit: int64(limit)})
	if err != nil {
		return nil, err
	}
	return withCold(ctx, q, retention.SnoozeTransitionsKind, rows, from, to, identityID, limit,
		func(row *sitedb.SnoozeTransition) string { return row.ID }, func(row *sitedb.SnoozeTransition) int64 { return row.OccurredAt })
}

// withCold are a range's rows of a kind of transition with those of its cold days that are not rows, the newest
// first, at most limit
func withCold[R any](ctx context.Context, q *sitedb.Queries, kind string, rows []*R, from, to int64, identityID *int64, limit int,
	id func(*R) string, at func(*R) int64) ([]*R, error) {
	isRow := map[string]bool{}
	for _, row := range rows {
		isRow[id(row)] = true
	}
	cold, err := coldEvents(ctx, q, kind, from, to, limit, false, func(event map[string]any) bool {
		return !isRow[fmt.Sprint(event["id"])] && (identityID == nil || event["identity_id"] == float64(*identityID))
	})
	if err != nil {
		return nil, err
	}
	for _, event := range cold {
		row := new(R)
		RowOf(kind, event, row)
		rows = append(rows, row)
	}
	slices.SortStableFunc(rows, func(a, b *R) int { return cmp.Compare(at(b), at(a)) })
	return rows[:min(len(rows), limit)], nil
}

// transitionPriority is how important a transition is when a day has more than its cold day holds, the most first: a
// louder alarm's before a quieter one's (alarms.Types), and a repeat after them all, as the transition before it says
// the alarm was alerting
func transitionPriority(event map[string]any) int {
	if event["reason"] == string(alarms.ByRepeat) {
		return len(alarms.Types)
	}
	return slices.Index(alarms.Types, alarms.Type(fmt.Sprint(event["alarm_type"])))
}

// transitionTable is what packaging needs of one table of transitions
type transitionTable struct {
	kind   string
	days   func(ctx context.Context, q *sitedb.Queries, since, before int64) ([]int64, error)
	rows   func(ctx context.Context, q *sitedb.Queries, from, to int64) ([]any, error)
	delete func(ctx context.Context, q *sitedb.Queries, before int64) error
}

var transitionTables = []transitionTable{
	{retention.AlarmTransitionsKind, func(ctx context.Context, q *sitedb.Queries, since, before int64) ([]int64, error) {
		return q.AlarmTransitionDaysWrittenSince(ctx, sitedb.AlarmTransitionDaysWrittenSinceParams{Since: since, Before: before})
	}, func(ctx context.Context, q *sitedb.Queries, from, to int64) ([]any, error) {
		return anys(q.AlarmTransitionsOfRange(ctx, sitedb.AlarmTransitionsOfRangeParams{From: from, To: to, Limit: eventRows}))
	}, func(ctx context.Context, q *sitedb.Queries, before int64) error {
		_, err := q.DeletePackagedAlarmTransitions(ctx, sitedb.DeletePackagedAlarmTransitionsParams{Before: before})
		return err
	}},
	{retention.SnoozeTransitionsKind, func(ctx context.Context, q *sitedb.Queries, since, before int64) ([]int64, error) {
		return q.SnoozeTransitionDaysWrittenSince(ctx, sitedb.SnoozeTransitionDaysWrittenSinceParams{Since: since, Before: before})
	}, func(ctx context.Context, q *sitedb.Queries, from, to int64) ([]any, error) {
		return anys(q.SnoozeTransitionsOfRange(ctx, sitedb.SnoozeTransitionsOfRangeParams{From: from, To: to, Limit: eventRows}))
	}, func(ctx context.Context, q *sitedb.Queries, before int64) error {
		_, err := q.DeletePackagedSnoozeTransitions(ctx, sitedb.DeletePackagedSnoozeTransitionsParams{Before: before})
		return err
	}},
}

// packageTransitions writes the transitions of each UTC day that ended and had one written since since, in ms, into
// the day's own cold day of each table, the oldest first, so they take no room from what a person did that day. Of a
// day with more than a cold day holds, the most important are kept (transitionPriority). When the server deletes rows,
// it then deletes those older than their hot days (retention.TransitionsHotDays) whose cold day was written after
// them, but for an open one, which stays a row until it is closed. A day that old with a cold day does not have all
// its rows, so it keeps the transitions its cold day has, and takes its rows over them.
func (db *ControlDB) packageTransitions(ctx context.Context, q *sitedb.Queries, since int64, now time.Time) error {
	hot := retention.HotSince(now, min(retention.TransitionsHotDays, db.ServerConfig.RetentionHotDays)).UnixMilli()
	for _, table := range transitionTables {
		days, err := table.days(ctx, q, since, now.UTC().Truncate(24*time.Hour).UnixMilli())
		if err != nil {
			return err
		}
		for _, day := range days {
			date := time.UnixMilli(day * dayMs).UTC().Format(time.DateOnly)
			rows, err := table.rows(ctx, q, day*dayMs, (day+1)*dayMs)
			if err != nil {
				return err
			}
			events := make([]map[string]any, 0, len(rows))
			for _, row := range slices.Backward(rows) {
				events = append(events, eventOf(table.kind, row))
			}
			if db.ServerConfig.RetentionDeleteRows && day*dayMs < hot {
				if events, err = withColdTransitions(ctx, q, table.kind, date, events); err != nil {
					return fmt.Errorf("%s: %w", date, err)
				}
			}
			packed, kept, err := fitEvents(nil, events, transitionPriority)
			if err != nil {
				return fmt.Errorf("%s: %w", date, err)
			}
			if dropped := len(events) - len(kept); dropped > 0 {
				slog.WarnContext(ctx, "A day has more transitions than a cold day holds, so the least important are not kept", "kind", table.kind, "date", date, "transitions", len(events), "dropped", dropped)
			}
			if _, read, err := retention.ReadEvents(packed); err != nil || len(read.Events) != len(kept) {
				return fmt.Errorf("%s: the packaged %s do not read back as they were written: %v", date, table.kind, err)
			}
			if err := upsertColdDay(ctx, q, table.kind, date, packed); err != nil {
				return err
			}
		}
		if db.ServerConfig.RetentionDeleteRows {
			if err := table.delete(ctx, q, hot); err != nil {
				return err
			}
		}
	}
	return nil
}

// withColdTransitions are a day's transitions with those its cold day of kind has, if it has one, the oldest first:
// rows are its transitions that are still rows, each of which takes the place of the cold day's of its ID
func withColdTransitions(ctx context.Context, q *sitedb.Queries, kind, date string, rows []map[string]any) ([]map[string]any, error) {
	cold, err := q.GetColdDay(ctx, sitedb.GetColdDayParams{Kind: kind, Date: date})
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
