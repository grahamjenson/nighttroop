package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"time"

	"github.com/grahamjenson/nighttroop/modules/sugarql"
	"github.com/grahamjenson/nighttroop/modules/workflow"
	"nighttroop.t1d.nz/data/events"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/alarms/alarming"
	"nighttroop.t1d.nz/utils/consts"
)

// The alarms of each site's identities (docs/alarms.md) are alarming workflows (utils/alarms/alarming), in the
// workflow DB: an identity has one open from when an alarm becomes active or is snoozed until none is. Its context has
// the alarm and snooze machines. Each step keeps the transitions of its machines in its record, and they are the
// alarm and snooze transitions that the pages read. Its push effects keep what each phone was sent. Each function is
// of one site, whose ID must be from the site's own context, never from a request.

const (
	// maxTransitionJSON is the most bytes of JSON a push keeps of what it sent: what an effect's result takes
	maxTransitionJSON = 2048
	// maxTransitions is the most transitions one read gives
	maxTransitions = 1000
	// maxAlarmings is the most open alarming workflows of a site that a check reads: one of each identity
	maxAlarmings = 1000
	// MaxSnoozeTransitionsADay is the most snoozes a site has of a day before a snooze of it is refused. The workflow DB
	// is every site's, and is in no site's size limit, so a client that acks without end must not fill it. 10
	// identities that each snooze all their alarms 10 times a day write fewer.
	MaxSnoozeTransitionsADay = 2000
	// MaxIdentitySnoozeTransitionsADay is the most of them one identity has of a day: a quarter of the site's, so an
	// identity that snoozes without end, as a follower's token can, leaves the site's other identities their snoozes
	MaxIdentitySnoozeTransitionsADay = MaxSnoozeTransitionsADay / 4
)

// ErrTooManySnoozes is that a site, or the identity, has its most snoozes of a day, so a snooze is not given
var ErrTooManySnoozes = errors.New("too many snoozes of the site in a day")

// AlarmingKind is the kind of the alarming workflows
const AlarmingKind = "alarming"

// AlarmEffects are the senders of the alarming workflow's effects that the alarm checker sets: the push of an alarm to
// the identity's phones. A push with none is sent as done, as it is in a test with no checker.
type AlarmEffects struct {
	Push SendEffect
}

// addAlarmingWorkflow adds the alarming workflow to the runner, with its push. Its OnMoved publishes each step's
// notify on bus, and logs its moves.
func (db *ControlDB) addAlarmingWorkflow(bus *events.SiteBus) error {
	m, err := alarming.Machine()
	if err != nil {
		return err
	}
	db.alarmingMachine = m
	err = db.WorkflowRunner.Add(KindOf(m), map[string]SendEffect{
		"push": func(ctx context.Context, e WorkflowEffect) (any, error) {
			if db.AlarmEffects.Push == nil {
				return nil, nil
			}
			return db.AlarmEffects.Push(ctx, e)
		},
	})
	if err != nil {
		return err
	}
	db.WorkflowRunner.OnMoved(KindOf(m), func(ctx context.Context, moved WorkflowMoved) {
		// A step by a time moves no alarm, so its context has the notify of the step before, told then
		var a struct{ Notify *alarming.Notify }
		if moved.Record.Input.Event != "" && json.Unmarshal(moved.Context, &a) == nil && a.Notify != nil {
			notifyAlarms(bus, moved.Of, *a.Notify)
		}
		db.logAlarmMoves(ctx, moved)
	})
	return nil
}

// notifyAlarms tells an identity's pages and Nightscout sockets of the alarms that a step of its alarming workflow
// moved. Each alarm is sent as the alarms collection has it, created as it becomes active, deleted as it becomes
// inactive, and updated as it changes state or is snoozed. The Nightscout socket gets the alarm event of its
// notifications and alerting alarms.
func notifyAlarms(bus *events.SiteBus, of WorkflowOf, n alarming.Notify) {
	siteID, identityID := of.SiteID, of.IdentityID
	for _, moved := range n.Alarms {
		alarm := &IdentityAlarm{IdentityID: identityID, Type: moved.Type, State: moved.State, SnoozedUntil: moved.SnoozedUntil}
		switch {
		case !moved.From.Active() && moved.State.Active():
			bus.Publish(siteID, events.ModelChange(siteID, events.Created, alarm))
		case moved.From.Active() && !moved.State.Active():
			bus.Publish(siteID, events.ModelChange(siteID, events.Deleted, alarm))
		default:
			bus.Publish(siteID, events.ModelChange(siteID, events.Updated, alarm))
		}
	}
	if len(n.Notifications) > 0 || !slices.Equal(n.Alerting, n.WasAlerting) {
		checked := alarms.Checked{IdentityID: identityID, Notifications: n.Notifications, Alerting: n.Alerting, WasAlerting: n.WasAlerting}
		bus.Publish(siteID, events.Event{Name: events.Alarm, SiteID: siteID, Attributes: checked, StartedAt: time.Now()})
	}
}

// logAlarmMoves is the alarming workflow's OnMoved: from the transitions a step keeps, it logs each alarm that became
// active or inactive, and the alarms a person snoozed, as one event, whether from the site or Nightscout
func (db *ControlDB) logAlarmMoves(ctx context.Context, moved WorkflowMoved) {
	of := moved.Of
	var snoozed []string
	var until int64
	var by alarms.Reason
	for _, tr := range transitionsOfMoves(moved.Record.Moves) {
		inactive := string(alarms.Inactive)
		switch {
		case tr.Snooze && tr.To == string(alarms.Asleep) && (tr.Reason == alarms.BySite || tr.Reason == alarms.ByNightscout):
			snoozed, until, by = append(snoozed, string(tr.Type)), tr.Until, tr.Reason
		case tr.Snooze:
		case tr.From == inactive && tr.To != inactive:
			db.Logs.AlarmCreatedEvent(ctx, of.SiteID, of.IdentityID, string(tr.Type))
		case tr.From != inactive && tr.To == inactive:
			db.Logs.AlarmDeletedEvent(ctx, of.SiteID, of.IdentityID, string(tr.Type))
		}
	}
	if len(snoozed) > 0 {
		db.Logs.AlarmSnoozedEvent(ctx, of.SiteID, of.IdentityID, snoozed, until, string(by))
	}
}

// AlarmDetails are the details of an alarm's transition to an active state from inactive: its rule as text, and the
// settings that made it true, as the values of the rule's variables
type AlarmDetails struct {
	Rule string         `json:"rule"`
	Vars map[string]any `json:"vars"`
}

// PushNotification is what a transition pushes, as its push effect keeps it: the notification (started, repeated or
// cleared) and the collapse ID that has it take the place of the alarm's last one on a device, then what each push
// registration was sent
type PushNotification struct {
	Notification string     `json:"notification"`
	CollapseID   string     `json:"collapse_id"`
	Sends        []PushSend `json:"sends,omitempty"`
	// NoPhone is why a started or repeated push reached no device, if it reached none: no_device, no_credential, or
	// why its first send failed (credential, token, service, limit or failed). NotAll is why the first send that
	// failed did, of a push that reached a device.
	NoPhone string `json:"no_phone,omitempty"`
	NotAll  string `json:"not_all,omitempty"`
	// ReadingMgdl is the newest glucose reading of the site as it pushed, in mg/dL, for an alarm of glucose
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

// AlarmPush is a push of an alarming workflow's push effect: the effect, which keeps what it sent, and the alarm's
// notification
type AlarmPush struct {
	WorkflowID   string
	EffectKey    string
	IdentityID   int64
	Notification alarms.Notification
	// ActiveSince is when the alarm became active, in ms: the pushes of one start of it are from then
	ActiveSince int64
	// Units are those the push says its reading in: the identity's, or the site's for a device of a mg/dL client
	Units consts.Units
	PushNotification
}

// AlarmPushOf is the push of an alarming workflow's push effect, with its collapse ID
func AlarmPushOf(e WorkflowEffect) (AlarmPush, error) {
	var p alarming.Push
	if err := json.Unmarshal(e.Payload, &p); err != nil {
		return AlarmPush{}, err
	}
	return AlarmPush{WorkflowID: e.WorkflowID, EffectKey: e.Key, IdentityID: e.Of.IdentityID, ActiveSince: p.ActiveSince,
		Notification:     alarms.Notification{Type: p.Type, Kind: p.Kind, At: p.At},
		PushNotification: PushNotification{Notification: string(p.Kind), CollapseID: CollapseID(e.Of.SiteID, e.Of.IdentityID, p.Type, p.ActiveSince)}}, nil
}

// CollapseID is 32 hex characters of the site, the identity, the alarm and when it became active, so each push of an
// alarm from its start to its clear has the same one
func CollapseID(siteID string, identityID int64, t alarms.Type, activeSince int64) string {
	id := sha256.Sum256(fmt.Appendf(nil, "%s/%d/%s/%d", siteID, identityID, t, activeSince))
	return hex.EncodeToString(id[:16])
}

// asJSON is a value as JSON, or nil when it is longer than a push keeps
func asJSON(value any) *string {
	packed, err := json.Marshal(value)
	if err != nil || len(packed) > maxTransitionJSON {
		return nil
	}
	return new(string(packed))
}

// RecordPush keeps on its push effect what a push sent. Errors that do not fit are cut shorter, and the sends that
// still do not fit are left out, the newest first, as the first say what the push was.
func (db *ControlDB) RecordPush(ctx context.Context, push AlarmPush) error {
	// After the runner keeps that the effect was sent, so that does not take the place of what the push sent. A sender
	// of a push must not call it before it returns, as the runner holds the effect's lock as it sends and keeps.
	defer db.WorkflowRunner.afterKept(push.WorkflowID, push.EffectKey)()
	push.Sends = slices.Clone(push.Sends)
	for limit := 128; limit >= 32 && asJSON(push.PushNotification) == nil; limit /= 2 {
		for i, send := range push.Sends {
			push.Sends[i].Error = send.Error[:min(len(send.Error), limit)]
		}
	}
	for len(push.Sends) > 0 && asJSON(push.PushNotification) == nil {
		push.Sends = push.Sends[:len(push.Sends)-1]
	}
	return db.Workflows.Queries.SetWorkflowEffectResult(ctx, workflowdb.SetWorkflowEffectResultParams{WorkflowID: push.WorkflowID,
		EffectKey: push.EffectKey, ResultJson: asJSON(push.PushNotification)})
}

// LastPushNoPhone is the newest push before p of the same start of its alarm (its collapse ID) that reached no device:
// the site is told of a start that reaches no device one time for each reason, not at each repeat
func (db *ControlDB) LastPushNoPhone(ctx context.Context, p AlarmPush) PushNotification {
	var last PushNotification
	row, err := db.Workflows.Queries.LastWorkflowEffectResult(ctx, workflowdb.LastWorkflowEffectResultParams{WorkflowID: p.WorkflowID, Name: "push",
		Before: p.EffectKey, At: p.Notification.At, CollapseID: p.CollapseID})
	if err == nil && row != nil {
		_ = json.Unmarshal([]byte(*row), &last)
	}
	return last
}

// OpenAlarming is an identity's open alarming workflow, as a check reads it
type OpenAlarming struct {
	ID         string
	IdentityID int64
	Alarming   alarming.Alarming
}

// OpenAlarmings are a site's open alarming workflows, by identity
func (db *ControlDB) OpenAlarmings(ctx context.Context, siteID string) (map[int64]*OpenAlarming, error) {
	rows, err := db.Workflows.Queries.SiteOpenWorkflows(ctx, workflowdb.SiteOpenWorkflowsParams{Kind: AlarmingKind, SiteID: siteID, Limit: maxAlarmings})
	if err != nil {
		return nil, err
	}
	open := map[int64]*OpenAlarming{}
	for _, row := range rows {
		a := &OpenAlarming{ID: row.ID, IdentityID: row.IdentityID}
		if err := json.Unmarshal([]byte(row.ContextJson), &a.Alarming); err != nil {
			return nil, fmt.Errorf("workflow %s: %w", row.ID, err)
		}
		open[row.IdentityID] = a
	}
	return open, nil
}

// AlarmingSites are the sites with an identity that has an open alarming workflow
func (db *ControlDB) AlarmingSites(ctx context.Context) ([]string, error) {
	return db.Workflows.Queries.OpenWorkflowSites(ctx, workflowdb.OpenWorkflowSitesParams{Kind: AlarmingKind, Limit: 100000})
}

// CheckAlarming gives an identity's alarming workflow a check at now, in ms, and runs it, so its pushes are sent: its
// open one, open, if the check is not the one it has or a repeat or the end of a snooze is due (alarming.Due), or a
// new one if the check opens one (triggers: when: of its YAML, which is alarming.Opens). Thus an alarm that stays as it was writes nothing each minute. It
// is the workflow's ID, or "" when it gave none the check.
func (db *ControlDB) CheckAlarming(ctx context.Context, siteID string, identityID int64, open *OpenAlarming, c alarming.Check, now int64) (string, error) {
	payload, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	if open == nil && !db.alarmingMachine.Starts("check", payload) {
		// No read of the workflow DB each minute for an identity with no alarm
		return "", nil
	}
	if open != nil {
		if last, err := json.Marshal(open.Alarming.Last); err == nil && string(last) == string(payload) && !open.Alarming.Due(now) {
			return "", nil
		}
	}
	id, err := AddWorkflowEventOrStart(ctx, db.Workflows, db.alarmingMachine, WorkflowOf{SiteID: siteID, IdentityID: identityID}, "check", payload, now)
	if err != nil || id == "" {
		return "", err
	}
	return id, db.WorkflowRunner.RunWorkflow(ctx, id, now)
}

// SnoozeAlarms snoozes an identity's alarms of types from now until until, in ms, by reason (alarms.BySite or
// alarms.ByNightscout): it gives the identity's alarming workflow, or a new one, the snooze, and runs it, so the
// alarms stop alerting at once. With onlyAlerting it snoozes only those that alert, as a Nightscout ack does. An alarm
// the code does not know, or a reason that is not a person's, is refused, and gives nothing. It is ErrTooManySnoozes,
// and gives nothing, when the alarms snoozed in the day before now would be more than MaxSnoozeTransitionsADay for the
// site, or MaxIdentitySnoozeTransitionsADay for the identity.
func (db *ControlDB) SnoozeAlarms(ctx context.Context, siteID string, identityID int64, types []alarms.Type, now, until int64, reason alarms.Reason, onlyAlerting bool) error {
	for _, t := range types {
		if _, _, err := (alarms.Machines{}).Snooze(t, now, until, reason); err != nil {
			return err
		}
	}
	if len(types) == 0 {
		return nil
	}
	// The identity's own share first, then the site's, which counts every identity's
	for _, share := range []struct {
		identityID *int64
		most       int64
	}{{&identityID, MaxIdentitySnoozeTransitionsADay}, {nil, MaxSnoozeTransitionsADay}} {
		count, err := db.CountSnoozes(ctx, siteID, share.identityID, now-24*time.Hour.Milliseconds())
		if err != nil {
			return err
		} else if count+int64(len(types)) > share.most {
			return ErrTooManySnoozes
		}
	}
	payload, err := json.Marshal(alarming.Snooze{Types: types, Until: until, Reason: reason, OnlyAlerting: onlyAlerting})
	if err != nil {
		return err
	}
	id, err := AddWorkflowEventOrStart(ctx, db.Workflows, db.alarmingMachine, WorkflowOf{SiteID: siteID, IdentityID: identityID}, "snooze", payload, now)
	if err != nil {
		return err
	}
	return db.WorkflowRunner.RunWorkflow(ctx, id, now)
}

// CountSnoozes is how many alarms a site's snoozes, or with identityID one identity's, asked to snooze from since, in
// ms, as the caps of SnoozeAlarms count them
func (db *ControlDB) CountSnoozes(ctx context.Context, siteID string, identityID *int64, since int64) (int64, error) {
	return db.Workflows.Queries.CountSiteWorkflowEventItems(ctx, workflowdb.CountSiteWorkflowEventItemsParams{Path: "$.input.payload.types",
		SiteID: siteID, Kind: AlarmingKind, Since: since, IdentityID: identityID, Event: "snooze"})
}

// transitionsOf are the transitions a record keeps, in the order of its moves
func transitionsOf(recordJSON string) []alarming.Transition {
	var rec workflow.Record
	if json.Unmarshal([]byte(recordJSON), &rec) != nil {
		return nil
	}
	return transitionsOfMoves(rec.Moves)
}

// transitionsOfMoves are the transitions of a step's moves, in their order
func transitionsOfMoves(moves []workflow.Move) []alarming.Transition {
	var all []alarming.Transition
	for _, move := range moves {
		var moved []alarming.Transition
		if move.Details != nil && json.Unmarshal(move.Details, &moved) == nil {
			all = append(all, moved...)
		}
	}
	return all
}

// IdentityAlarm is one of an identity's alarms as its banner shows it: its state, and when its snooze ends, if it is
// snoozed. ActiveSince is when it became active, 0 while it is not, and Vars the settings its rule was last checked
// with, as the threshold its banner says.
type IdentityAlarm struct {
	IdentityID   int64
	Type         alarms.Type
	State        alarms.State
	SnoozedUntil *int64
	ActiveSince  int64
	Vars         sugarql.Vars
}

// GetIdentityID is the identity whose alarm it is, so its events stream sends it only to that identity
func (a IdentityAlarm) GetIdentityID() int64 { return a.IdentityID }

// IdentityAlarms are an identity's alarms that are not inactive and, with snoozed, those snoozed at now that are, the
// most urgent first, as alarms.Types orders them, from its open alarming workflow. An identity with none has none.
func (db *ControlDB) IdentityAlarms(ctx context.Context, siteID string, identityID int64, snoozed bool, now int64) ([]*IdentityAlarm, error) {
	row, err := db.Workflows.Queries.GetOpenWorkflow(ctx, workflowdb.GetOpenWorkflowParams{Kind: AlarmingKind, SiteID: siteID, IdentityID: identityID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var a alarming.Alarming
	if err := json.Unmarshal([]byte(row.ContextJson), &a); err != nil {
		return nil, err
	}
	var found []*IdentityAlarm
	for _, t := range alarms.Types {
		alarm := &IdentityAlarm{IdentityID: identityID, Type: t, State: alarms.Inactive, Vars: a.Last.Vars[t]}
		if m, ok := a.Machines.Alarms[t]; ok && m.State.Known() {
			alarm.State, alarm.ActiveSince = m.State, m.ActiveSince
		}
		if s, ok := a.Machines.Snoozes[t]; ok && s.State.StopsAlarm() && s.Until > now {
			alarm.SnoozedUntil = new(s.Until)
		}
		if alarm.State.Active() || (snoozed && alarm.SnoozedUntil != nil) {
			found = append(found, alarm)
		}
	}
	return found, nil
}

// AlarmTransition is a move of an identity's alarm machine to a state, from its alarming workflow's record: when, why,
// the rule and settings that made it active, and its push. It lasted until the machine's next transition (EndedAt), if
// the read has it.
type AlarmTransition struct {
	ID                   string
	IdentityID           int64
	AlarmType            string
	State                string
	Reason               string
	DetailsJson          *string
	PushNotificationJson *string
	PushNotificationAt   *int64
	OccurredAt           int64
	EndedAt              *int64
}

// SnoozeTransition is a move of an identity's snooze machine, as AlarmTransition is of its alarm machine. Until is
// when a snooze ends.
type SnoozeTransition struct {
	ID         string
	IdentityID int64
	AlarmType  string
	State      string
	Reason     string
	Until      *int64
	OccurredAt int64
	EndedAt    *int64
}

// AlarmTransitions are a site's alarm transitions that occurred from from up to, not including, to, in ms, of one
// identity or, with none, of the site, the newest first, at most limit of them. A transition is of when it occurred, so
// a state still open that started before from is not one of them. A transition ends at the next of its machine that
// the read has, so one that ended after to reads as open.
func (db *ControlDB) AlarmTransitions(ctx context.Context, siteID string, from, to int64, identityID *int64, limit int) ([]*AlarmTransition, error) {
	h, err := db.alarmHistory(ctx, siteID, from, to, identityID, limit, true)
	return h.alarms, err
}

// SnoozeTransitions are a site's snooze transitions, as AlarmTransitions are the alarm ones
func (db *ControlDB) SnoozeTransitions(ctx context.Context, siteID string, from, to int64, identityID *int64, limit int) ([]*SnoozeTransition, error) {
	h, err := db.alarmHistory(ctx, siteID, from, to, identityID, limit, false)
	return h.snoozes, err
}

type alarmHistory struct {
	alarms  []*AlarmTransition
	snoozes []*SnoozeTransition
}

// alarmHistory reads the transitions of a site's alarming workflows from their records, the newest first, with the
// pushes of the alarm transitions from their push effects
func (db *ControlDB) alarmHistory(ctx context.Context, siteID string, from, to int64, identityID *int64, limit int, withPushes bool) (alarmHistory, error) {
	var h alarmHistory
	limit = min(limit, maxTransitions)
	records, err := db.Workflows.Queries.SiteWorkflowRecordsOfRange(ctx, workflowdb.SiteWorkflowRecordsOfRangeParams{SiteID: siteID, Kind: AlarmingKind,
		From: from, To: to, IdentityID: identityID, Limit: int64(maxTransitions)})
	if err != nil {
		return h, err
	}
	pushes := map[string]*workflowdb.WorkflowEffect{}
	if withPushes {
		effects, err := db.Workflows.Queries.SiteWorkflowEffectsOfRange(ctx, workflowdb.SiteWorkflowEffectsOfRangeParams{SiteID: siteID, Kind: AlarmingKind,
			From: from, To: to, IdentityID: identityID, Name: "push", Limit: int64(maxTransitions)})
		if err != nil {
			return h, err
		}
		for _, e := range effects {
			pushes[e.WorkflowID+"/"+e.EffectKey] = e
		}
	}
	// The records are read the newest first, and their transitions are found the oldest first, so each ends the one of
	// its machine before it
	type machine struct {
		identityID int64
		t          string
		snooze     bool
	}
	open := map[machine]*int64{}
	for _, row := range slices.Backward(records) {
		for i, tr := range transitionsOf(row.RecordJson) {
			if tr.At < from || tr.At >= to {
				continue
			}
			id, at := fmt.Sprintf("%s.%d.%d", row.WorkflowID, row.Seq, i), tr.At
			key := machine{row.IdentityID, string(tr.Type), tr.Snooze}
			if ended := open[key]; ended != nil {
				*ended = at
			}
			var endedAt int64 = -1
			open[key] = &endedAt
			if tr.Snooze {
				s := &SnoozeTransition{ID: id, IdentityID: row.IdentityID, AlarmType: string(tr.Type), State: tr.To, Reason: string(tr.Reason), OccurredAt: at}
				if tr.To == string(alarms.Asleep) {
					s.Until = new(tr.Until)
				}
				s.EndedAt = &endedAt
				h.snoozes = append(h.snoozes, s)
				continue
			}
			a := &AlarmTransition{ID: id, IdentityID: row.IdentityID, AlarmType: string(tr.Type), State: tr.To, Reason: string(tr.Reason), OccurredAt: at, EndedAt: &endedAt}
			if tr.Rule != "" {
				a.DetailsJson = asJSON(AlarmDetails{Rule: tr.Rule, Vars: tr.Vars})
			}
			if tr.Push != "" {
				a.PushNotificationJson, a.PushNotificationAt = pushOf(row, tr, pushes)
			}
			h.alarms = append(h.alarms, a)
		}
	}
	for _, a := range h.alarms {
		if *a.EndedAt < 0 {
			a.EndedAt = nil
		}
	}
	for _, s := range h.snoozes {
		if *s.EndedAt < 0 {
			s.EndedAt = nil
		}
	}
	// The newest first, as the records were read: a later transition of a time is newer
	slices.Reverse(h.alarms)
	slices.Reverse(h.snoozes)
	sort.SliceStable(h.alarms, func(i, j int) bool { return h.alarms[i].OccurredAt > h.alarms[j].OccurredAt })
	sort.SliceStable(h.snoozes, func(i, j int) bool { return h.snoozes[i].OccurredAt > h.snoozes[j].OccurredAt })
	h.alarms, h.snoozes = h.alarms[:min(len(h.alarms), limit)], h.snoozes[:min(len(h.snoozes), limit)]
	return h, nil
}

// pushOf is what an alarm transition's push sent, from its push effect in the same record, and when it was sent: the
// effect's result once the push is done, else its notification. A push with no registration to send to was not tried,
// so it has no time. A transition of an identity with no phone to push to has no push effect: it reached no device.
func pushOf(row *workflowdb.SiteWorkflowRecordsOfRangeRow, tr alarming.Transition, pushes map[string]*workflowdb.WorkflowEffect) (*string, *int64) {
	if tr.NoPhone {
		// A cleared push that reaches no device is only not sent, as when it has no registration
		noPhone := "no_device"
		if tr.Push == alarms.Cleared {
			noPhone = ""
		}
		return asJSON(PushNotification{Notification: string(tr.Push), NoPhone: noPhone}), nil
	}
	var rec workflow.Record
	if json.Unmarshal([]byte(row.RecordJson), &rec) != nil {
		return nil, nil
	}
	for _, e := range rec.Effects {
		var p alarming.Push
		if e.Name != "push" || json.Unmarshal(e.Payload, &p) != nil || p.Type != tr.Type || p.Kind != tr.Push || p.At != tr.At {
			continue
		}
		effect := pushes[row.WorkflowID+"/"+e.Key]
		if effect == nil || effect.ResultJson == nil {
			return asJSON(PushNotification{Notification: string(p.Kind)}), nil
		}
		var sent PushNotification
		if json.Unmarshal([]byte(*effect.ResultJson), &sent) == nil && len(sent.Sends) > 0 {
			return effect.ResultJson, effect.SentAt
		}
		return effect.ResultJson, nil
	}
	return nil, nil
}

// TrimWorkflows deletes each workflow that ended longer ago than the keep of its kind, which its YAML says (keep): a
// job's, of which there is one each minute, is kept a shorter time than an identity's alarms, and the daily stats
// keep how each day went (SummariseWorkflows). It also deletes what is older than the longest keep: the workflows of
// a kind that is not added, and the records and the effects of the workflows still open. It is how many were deleted.
func (db *ControlDB) TrimWorkflows(ctx context.Context, now time.Time) (int64, error) {
	kept := db.WorkflowRunner.Kept()
	if len(kept) == 0 {
		return 0, nil
	}
	keeps := slices.Sorted(maps.Keys(kept))
	before := now.Add(-keeps[len(keeps)-1]).UnixMilli()
	trims := []func(context.Context, int64) (int64, error){}
	for _, keep := range keeps {
		trims = append(trims, func(ctx context.Context, _ int64) (int64, error) {
			return db.Workflows.Queries.DeleteOldWorkflowsOfKinds(ctx, workflowdb.DeleteOldWorkflowsOfKindsParams{
				Before: now.Add(-keep).UnixMilli(), Kinds: kept[keep]})
		})
	}
	var deleted int64
	for _, trim := range append(trims,
		func(ctx context.Context, before int64) (int64, error) {
			return db.Workflows.Queries.DeleteOldWorkflows(ctx, workflowdb.DeleteOldWorkflowsParams{Before: before})
		},
		func(ctx context.Context, before int64) (int64, error) {
			return db.Workflows.Queries.DeleteOldWorkflowRecords(ctx, workflowdb.DeleteOldWorkflowRecordsParams{Before: before})
		},
		func(ctx context.Context, before int64) (int64, error) {
			return db.Workflows.Queries.DeleteOldWorkflowEffects(ctx, workflowdb.DeleteOldWorkflowEffectsParams{Before: before})
		},
	) {
		// Each delete is of at most 10000 rows, so the write lock is not held long
		for {
			n, err := trim(ctx, before)
			deleted += n
			if err != nil {
				return deleted, err
			} else if n < 10000 {
				break
			}
		}
	}
	return deleted, nil
}

// DeleteSiteAlarms deletes every workflow of a site, as the site is deleted, or with identityID, of one of its
// identities, as the identity is deleted. The site's own workflow is kept, as its effect deletes the site.
func (db *ControlDB) DeleteSiteAlarms(ctx context.Context, siteID string, identityID *int64) error {
	return db.Workflows.Queries.DeleteSiteWorkflows(ctx, workflowdb.DeleteSiteWorkflowsParams{SiteID: siteID, IdentityID: identityID,
		Keep: db.siteMachine.Definition.Name})
}
