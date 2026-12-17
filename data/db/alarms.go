package db

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"nighttroop.t1d.nz/data/sql/alarmsdb"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/consts"
)

// The alarm and snooze machines of each site's identities (docs/alarms.md), in the alarms DB: each machine's row
// (alarms, snoozes) and each state it was in (alarm_transitions, snooze_transitions). A transition is written in one
// transaction with its machine's row: it closes the machine's open transition and opens its new one. Each function is
// of one site, whose ID must be from the site's own context, never from a request.

const (
	// maxTransitionJSON is the most bytes of JSON a transition is written with: what its column takes
	maxTransitionJSON = 2048
	// maxTransitions is the most transitions one read gives
	maxTransitions = 1000
	// TransitionDays is how many days a closed transition is kept from when it started
	TransitionDays = 90
	// MaxSnoozeTransitionsADay is the most snooze transitions a site has of a day before a snooze of it is refused. The
	// alarms DB is every site's, and is in no site's size limit, so a client that acks without end must not fill it.
	// 10 identities that each snooze all their alarms 10 times a day write fewer.
	MaxSnoozeTransitionsADay = 2000
	// MaxIdentitySnoozeTransitionsADay is the most of them one identity has of a day: a quarter of the site's, so an
	// identity that snoozes without end, as a follower's token can, leaves the site's other identities their snoozes
	MaxIdentitySnoozeTransitionsADay = MaxSnoozeTransitionsADay / 4
)

// ErrTooManySnoozes is that a site, or the identity, has its most snooze transitions of a day, so a snooze is not written
var ErrTooManySnoozes = errors.New("too many snoozes of the site in a day")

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
	// NoPhone is why a started or repeated push reached no device, if it reached none: no_device, no_credential, or
	// why its first send failed (credential, token, service, limit or failed). NotAll is why the first send that
	// failed did, of a push that reached a device.
	NoPhone string `json:"no_phone,omitempty"`
	NotAll  string `json:"not_all,omitempty"`
	// ReadingMgdl is the newest glucose reading of the check that pushed, in mg/dL, for an alarm of glucose
	ReadingMgdl *float64 `json:"reading_mgdl,omitempty"`
	// ReadingMinutes is how many minutes old that reading was, if it was too old to be glucose now: the push says it
	ReadingMinutes int64 `json:"reading_minutes,omitempty"`
}

// PushSend is one push registration that a transition's push was sent to and its app, never its token, and why it
// was not sent, if it was not
type PushSend struct {
	RegistrationID int64  `json:"registration_id"`
	App            string `json:"app"`
	Error          string `json:"error,omitempty"`
	// Attempts is how many times it was sent, when more than once: the error, if there is one, is the last's
	Attempts int `json:"attempts,omitempty"`
	// Reason is why it was not sent, in short, which the push keeps of its first send that failed (NoPhone, NotAll)
	Reason string `json:"-"`
}

// AlarmPush is a push that a written transition sends once it is committed
type AlarmPush struct {
	TransitionID string
	IdentityID   int64
	Notification alarms.Notification
	// ActiveSince is when the alarm became active, in ms: the pushes of one start of it are from then
	ActiveSince int64
	// Units are those the push says its reading in: the identity's, or the site's for a device of a mg/dL client
	Units consts.Units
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
	Alarms  map[int64]map[alarms.Type]*alarmsdb.Alarm
	Snoozes map[int64]map[alarms.Type]*alarmsdb.Snooze
}

// ReadMachines reads every machine of a site, in q's transaction. A row of an alarm type the code does not know, as a
// later version of the server could write, is left out.
func ReadMachines(ctx context.Context, q *alarmsdb.Queries, siteID string) (Machines, error) {
	m := Machines{Alarms: map[int64]map[alarms.Type]*alarmsdb.Alarm{}, Snoozes: map[int64]map[alarms.Type]*alarmsdb.Snooze{}}
	alarmRows, err := q.SiteAlarms(ctx, alarmsdb.SiteAlarmsParams{SiteID: siteID})
	if err != nil {
		return m, err
	}
	snoozeRows, err := q.SiteSnoozes(ctx, alarmsdb.SiteSnoozesParams{SiteID: siteID})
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
func WriteStep(ctx context.Context, q *alarmsdb.Queries, siteID string, identityID int64, rows Machines, r alarms.Result) ([]*alarmsdb.Alarm, []AlarmPush, error) {
	for _, tr := range r.SnoozeTransitions {
		var until *int64
		if tr.To == alarms.Asleep {
			until = &tr.Until
		}
		row := &alarmsdb.Snooze{SiteID: siteID, IdentityID: identityID, AlarmType: string(tr.Type), State: string(tr.To), TransitionID: utils.NextID(), Since: tr.At, Until: tr.Until}
		err := writeSnooze(ctx, q, rows.Snoozes[identityID][tr.Type], row, alarmsdb.CreateSnoozeTransitionParams{ID: row.TransitionID, SiteID: siteID, IdentityID: identityID,
			AlarmType: row.AlarmType, State: row.State, Reason: string(tr.Reason), Until: until, OccurredAt: tr.At})
		if err != nil {
			return nil, nil, err
		}
	}
	var written []*alarmsdb.Alarm
	var pushes []AlarmPush
	for _, tr := range r.AlarmTransitions {
		last, machine := rows.Alarms[identityID][tr.Type], r.Machines.Alarms[tr.Type]
		row := &alarmsdb.Alarm{SiteID: siteID, IdentityID: identityID, AlarmType: string(tr.Type), State: string(tr.To), TransitionID: utils.NextID(),
			Since: machine.Since, ActiveSince: machine.ActiveSince, NotifiedAt: machine.NotifiedAt}
		create := alarmsdb.CreateAlarmTransitionParams{ID: row.TransitionID, SiteID: siteID, IdentityID: identityID, AlarmType: row.AlarmType, State: row.State,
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
			push := AlarmPush{TransitionID: row.TransitionID, IdentityID: identityID, Notification: *tr.Push, ActiveSince: since,
				PushNotification: PushNotification{Notification: string(tr.Push.Kind), CollapseID: CollapseID(siteID, identityID, tr.Type, since)}}
			create.PushNotificationJson = asJSON(push.PushNotification)
			pushes = append(pushes, push)
		}
		if last != nil {
			if _, err := q.EndAlarmTransition(ctx, alarmsdb.EndAlarmTransitionParams{ID: last.TransitionID, SiteID: siteID, EndedAt: tr.At}); err != nil {
				return nil, nil, err
			}
		}
		if err := errors.Join(q.CreateAlarmTransition(ctx, create), q.UpsertAlarm(ctx, alarmsdb.UpsertAlarmParams(*row))); err != nil {
			return nil, nil, err
		}
		written = append(written, row)
	}
	return written, pushes, nil
}

// writeSnooze closes a snooze machine's open transition, opens its new one and keeps its row
func writeSnooze(ctx context.Context, q *alarmsdb.Queries, last, row *alarmsdb.Snooze, create alarmsdb.CreateSnoozeTransitionParams) error {
	if last != nil {
		if _, err := q.EndSnoozeTransition(ctx, alarmsdb.EndSnoozeTransitionParams{ID: last.TransitionID, SiteID: row.SiteID, EndedAt: create.OccurredAt}); err != nil {
			return err
		}
	}
	return errors.Join(q.CreateSnoozeTransition(ctx, create), q.UpsertSnooze(ctx, alarmsdb.UpsertSnoozeParams(*row)))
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
// alarms.ByNightscout), in q's transaction, which must be a write's (ControlDB.WriteAlarms), so the snoozes it reads are not changed before it
// commits. Each snooze machine goes to snoozed, and the checker then moves the alarms. It is the snoozes written, to
// publish once committed. It is ErrTooManySnoozes, and writes nothing, when the snooze transitions of the day before
// now would be more than MaxIdentitySnoozeTransitionsADay for the identity, or MaxSnoozeTransitionsADay for the site.
func SnoozeAlarms(ctx context.Context, q *alarmsdb.Queries, siteID string, identityID int64, types []alarms.Type, now, until int64, reason alarms.Reason) ([]*alarmsdb.Snooze, error) {
	// The identity's own share first, then the site's, which counts every identity's
	for _, share := range []struct {
		identityID *int64
		most       int64
	}{{&identityID, MaxIdentitySnoozeTransitionsADay}, {nil, MaxSnoozeTransitionsADay}} {
		count, err := q.CountSnoozeTransitionsSince(ctx, alarmsdb.CountSnoozeTransitionsSinceParams{SiteID: siteID, IdentityID: share.identityID, Since: now - 24*time.Hour.Milliseconds()})
		if err != nil {
			return nil, err
		} else if count+int64(len(types)) > share.most {
			return nil, ErrTooManySnoozes
		}
	}
	rows, err := q.IdentitySnoozes(ctx, alarmsdb.IdentitySnoozesParams{SiteID: siteID, IdentityID: identityID})
	if err != nil {
		return nil, err
	}
	m := Machines{Snoozes: map[int64]map[alarms.Type]*alarmsdb.Snooze{}}
	for _, row := range rows {
		put(m.Snoozes, identityID, alarms.Type(row.AlarmType), row)
	}
	var written []*alarmsdb.Snooze
	for _, t := range types {
		machine, tr, err := m.Of(identityID).Snooze(t, now, until, reason)
		if err != nil {
			return nil, err
		}
		row := &alarmsdb.Snooze{SiteID: siteID, IdentityID: identityID, AlarmType: string(t), State: string(machine.State), TransitionID: utils.NextID(), Since: machine.Since, Until: machine.Until}
		if err := writeSnooze(ctx, q, m.Snoozes[identityID][t], row, alarmsdb.CreateSnoozeTransitionParams{ID: row.TransitionID, SiteID: siteID, IdentityID: identityID,
			AlarmType: row.AlarmType, State: row.State, Reason: string(tr.Reason), Until: &tr.Until, OccurredAt: tr.At}); err != nil {
			return nil, err
		}
		written = append(written, row)
	}
	return written, nil
}

// RecordPush writes what a transition's push sent, and when. A push with no registration to send to was not tried,
// so it has no time, only why it reached no device.
func RecordPush(ctx context.Context, q *alarmsdb.Queries, siteID string, push AlarmPush, at int64) error {
	pushedAt := &at
	if len(push.Sends) == 0 {
		pushedAt = nil
	}
	// Errors that do not fit are cut shorter, so the registrations that failed do not take the place of the others
	push.Sends = slices.Clone(push.Sends)
	for limit := 128; limit >= 32 && asJSON(push.PushNotification) == nil; limit /= 2 {
		for i, send := range push.Sends {
			push.Sends[i].Error = send.Error[:min(len(send.Error), limit)]
		}
	}
	// The sends that still do not fit are left out, the newest first, as the first say what the push was
	for len(push.Sends) > 0 && asJSON(push.PushNotification) == nil {
		push.Sends = push.Sends[:len(push.Sends)-1]
	}
	return q.PushedAlarmTransition(ctx, alarmsdb.PushedAlarmTransitionParams{ID: push.TransitionID, SiteID: siteID, PushNotificationAt: pushedAt, PushNotificationJson: asJSON(push.PushNotification)})
}

// WriteAlarms runs write in one write transaction of the alarms DB, and commits it if write returns no error
func (db *ControlDB) WriteAlarms(ctx context.Context, write func(q *alarmsdb.Queries) error) error {
	tx, err := db.Alarms.SQLiteDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := write(db.Alarms.Queries.WithTx(tx)); err != nil {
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
// most urgent first, as alarms.Types orders them. An alarm in a state the code does not know is inactive, as a check
// steps it.
func IdentityAlarms(ctx context.Context, q *alarmsdb.Queries, siteID string, identityID int64, snoozed bool, now int64) ([]*IdentityAlarm, error) {
	alarmRows, err := q.IdentityAlarms(ctx, alarmsdb.IdentityAlarmsParams{SiteID: siteID, IdentityID: identityID})
	if err != nil {
		return nil, err
	}
	snoozeRows, err := q.IdentitySnoozes(ctx, alarmsdb.IdentitySnoozesParams{SiteID: siteID, IdentityID: identityID})
	if err != nil {
		return nil, err
	}
	var found []*IdentityAlarm
	for _, t := range alarms.Types {
		a := &IdentityAlarm{IdentityID: identityID, Type: t, State: alarms.Inactive}
		if i := slices.IndexFunc(alarmRows, func(row *alarmsdb.Alarm) bool { return row.AlarmType == string(t) }); i >= 0 && alarms.State(alarmRows[i].State).Known() {
			a.State = alarms.State(alarmRows[i].State)
		}
		if i := slices.IndexFunc(snoozeRows, func(row *alarmsdb.Snooze) bool { return row.AlarmType == string(t) }); i >= 0 &&
			snoozeRows[i].State == string(alarms.Asleep) && snoozeRows[i].Until > now {
			a.SnoozedUntil = &snoozeRows[i].Until
		}
		if a.State != alarms.Inactive || (snoozed && a.SnoozedUntil != nil) {
			found = append(found, a)
		}
	}
	return found, nil
}

// AlarmTransitions are a site's alarm transitions that occurred from from up to, not including, to, in ms, of one
// identity or, with none, of the site, the newest first, at most limit of them. A transition is of when it occurred, so
// a state still open that started before from is not one of them.
func AlarmTransitions(ctx context.Context, q *alarmsdb.Queries, siteID string, from, to int64, identityID *int64, limit int) ([]*alarmsdb.AlarmTransition, error) {
	return q.AlarmTransitionsOfRange(ctx, alarmsdb.AlarmTransitionsOfRangeParams{SiteID: siteID, From: from, To: to, IdentityID: identityID, Limit: int64(min(limit, maxTransitions))})
}

// SnoozeTransitions are a site's snooze transitions, as AlarmTransitions are the alarm ones
func SnoozeTransitions(ctx context.Context, q *alarmsdb.Queries, siteID string, from, to int64, identityID *int64, limit int) ([]*alarmsdb.SnoozeTransition, error) {
	return q.SnoozeTransitionsOfRange(ctx, alarmsdb.SnoozeTransitionsOfRangeParams{SiteID: siteID, From: from, To: to, IdentityID: identityID, Limit: int64(min(limit, maxTransitions))})
}

// TrimAlarmTransitions deletes the closed transitions of every site that started more than TransitionDays before now.
// An open transition is its machine's state, so it is kept however old it is. It deletes, as old, the workflows that
// ended, and the old records and the old effects of every workflow. It is how many were deleted.
func (db *ControlDB) TrimAlarmTransitions(ctx context.Context, now time.Time) (int64, error) {
	before := now.AddDate(0, 0, -TransitionDays).UnixMilli()
	var deleted int64
	for _, trim := range []func(context.Context, int64) (int64, error){
		func(ctx context.Context, before int64) (int64, error) {
			return db.Alarms.Queries.DeleteOldAlarmTransitions(ctx, alarmsdb.DeleteOldAlarmTransitionsParams{Before: before})
		},
		func(ctx context.Context, before int64) (int64, error) {
			return db.Alarms.Queries.DeleteOldSnoozeTransitions(ctx, alarmsdb.DeleteOldSnoozeTransitionsParams{Before: before})
		},
		func(ctx context.Context, before int64) (int64, error) {
			return db.Workflows.Queries.DeleteOldWorkflows(ctx, workflowdb.DeleteOldWorkflowsParams{Before: before})
		},
		func(ctx context.Context, before int64) (int64, error) {
			return db.Workflows.Queries.DeleteOldWorkflowRecords(ctx, workflowdb.DeleteOldWorkflowRecordsParams{Before: before})
		},
		func(ctx context.Context, before int64) (int64, error) {
			return db.Workflows.Queries.DeleteOldWorkflowEffects(ctx, workflowdb.DeleteOldWorkflowEffectsParams{Before: before})
		},
	} {
		// Each delete is of at most 10000 rows, so the write lock is not held long
		for {
			n, err := trim(ctx, before)
			deleted += n
			if err != nil || n < 10000 {
				if err != nil {
					return deleted, err
				}
				break
			}
		}
	}
	return deleted, nil
}

// DeleteSiteAlarms deletes every machine, transition and workflow of a site, as the site is deleted, or with identityID,
// of one of its identities, as the identity is deleted. The site's own workflow is kept, as its effect deletes the site.
func (db *ControlDB) DeleteSiteAlarms(ctx context.Context, siteID string, identityID *int64) error {
	err := db.Workflows.Queries.DeleteSiteWorkflows(ctx, workflowdb.DeleteSiteWorkflowsParams{SiteID: siteID, IdentityID: identityID,
		Keep: db.siteMachine.Definition.Name})
	return errors.Join(err, db.WriteAlarms(ctx, func(q *alarmsdb.Queries) error {
		return errors.Join(q.DeleteSiteAlarms(ctx, alarmsdb.DeleteSiteAlarmsParams{SiteID: siteID, IdentityID: identityID}),
			q.DeleteSiteSnoozes(ctx, alarmsdb.DeleteSiteSnoozesParams{SiteID: siteID, IdentityID: identityID}),
			q.DeleteSiteAlarmTransitions(ctx, alarmsdb.DeleteSiteAlarmTransitionsParams{SiteID: siteID, IdentityID: identityID}),
			q.DeleteSiteSnoozeTransitions(ctx, alarmsdb.DeleteSiteSnoozeTransitionsParams{SiteID: siteID, IdentityID: identityID}))
	}))
}
