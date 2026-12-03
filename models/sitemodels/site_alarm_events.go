package sitemodels

import (
	"encoding/json"

	"nighttroop.t1d.nz/data/sql/sitedb"
)

// AlarmEvent is one thing that happened to an identity's alarm: it started, cleared, was snoozed until a time, or was
// pushed to a device, with its details as they were recorded
type AlarmEvent struct {
	ID           string          `json:"id"`
	IdentityID   int64           `json:"identity_id"`
	IdentityName *string         `json:"identity_name"`
	AlarmType    string          `json:"alarm_type"`
	Kind         string          `json:"kind"`
	UntilAt      *int64          `json:"until_at"`
	Details      json.RawMessage `json:"details"`
	OccurredAt   int64           `json:"occurred_at"`
}

// AlarmEventFromDB is the alarm event of a row, with the name of its identity from names, if the site still has it
func AlarmEventFromDB(row *sitedb.AlarmEvent, names map[int64]string) *AlarmEvent {
	event := &AlarmEvent{ID: row.ID, IdentityID: row.IdentityID, AlarmType: row.AlarmType, Kind: row.Kind, UntilAt: row.UntilAt, OccurredAt: row.OccurredAt}
	if name, ok := names[row.IdentityID]; ok {
		event.IdentityName = &name
	}
	if row.DetailsJson != nil {
		event.Details = json.RawMessage(*row.DetailsJson)
	}
	return event
}
