package sitemodels

import (
	"encoding/json"

	"nighttroop.t1d.nz/data/sql/alarmsdb"
)

// AlarmEvent is one state of one of an identity's machines (docs/alarms.md): its alarm, or its alarm's snooze, was in
// a state, for a reason, from when it occurred until it ended. A state that has not ended has no ended_at. An alarm's
// state has the rule and settings that made it active, and the push it sent; a snooze's has when it ends.
type AlarmEvent struct {
	ID           string  `json:"id"`
	IdentityID   int64   `json:"identity_id"`
	IdentityName *string `json:"identity_name"`
	AlarmType    string  `json:"alarm_type"`
	// Machine is alarm or snooze
	Machine string `json:"machine"`
	State   string `json:"state"`
	Reason  string `json:"reason"`
	// Until is when a snooze ends, if nothing ends it first
	Until              *int64          `json:"until"`
	Details            json.RawMessage `json:"details"`
	PushNotification   json.RawMessage `json:"push_notification"`
	PushNotificationAt *int64          `json:"push_notification_at"`
	OccurredAt         int64           `json:"occurred_at"`
	EndedAt            *int64          `json:"ended_at"`
}

// The machines an alarm event is of
const (
	AlarmMachine  = "alarm"
	SnoozeMachine = "snooze"
)

// AlarmEventFromAlarmTransition is the alarm event of an alarm transition, with the name of its identity from names,
// if the site still has it
func AlarmEventFromAlarmTransition(row *alarmsdb.AlarmTransition, names map[int64]string) *AlarmEvent {
	event := &AlarmEvent{ID: row.ID, IdentityID: row.IdentityID, IdentityName: nameOf(names, row.IdentityID), AlarmType: row.AlarmType, Machine: AlarmMachine,
		State: row.State, Reason: row.Reason, PushNotificationAt: row.PushNotificationAt, OccurredAt: row.OccurredAt, EndedAt: row.EndedAt}
	if row.DetailsJson != nil {
		event.Details = json.RawMessage(*row.DetailsJson)
	}
	if row.PushNotificationJson != nil {
		event.PushNotification = json.RawMessage(*row.PushNotificationJson)
	}
	return event
}

// AlarmEventFromSnoozeTransition is the alarm event of a snooze transition, with the name of its identity from names,
// if the site still has it
func AlarmEventFromSnoozeTransition(row *alarmsdb.SnoozeTransition, names map[int64]string) *AlarmEvent {
	return &AlarmEvent{ID: row.ID, IdentityID: row.IdentityID, IdentityName: nameOf(names, row.IdentityID), AlarmType: row.AlarmType, Machine: SnoozeMachine,
		State: row.State, Reason: row.Reason, Until: row.Until, OccurredAt: row.OccurredAt, EndedAt: row.EndedAt}
}

func nameOf(names map[int64]string, identityID int64) *string {
	if name, ok := names[identityID]; ok {
		return &name
	}
	return nil
}
