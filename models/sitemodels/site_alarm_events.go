package sitemodels

import (
	"encoding/json"

	"nighttroop.t1d.nz/data/sql/sitedb"
)

// AlarmEvent is one thing that happened to an identity's alarm: it was active, or was snoozed, from a time for a
// duration, or was pushed to a device at a time, with its details as they were recorded. An alarm that is still
// active, and a push, have no duration.
type AlarmEvent struct {
	ID           string          `json:"id"`
	IdentityID   int64           `json:"identity_id"`
	IdentityName *string         `json:"identity_name"`
	AlarmType    string          `json:"alarm_type"`
	Kind         string          `json:"kind"`
	DurationMs   *int64          `json:"duration_ms"`
	Details      json.RawMessage `json:"details"`
	OccurredAt   int64           `json:"occurred_at"`
}

// AlarmEventFromDB is the alarm event of a row, with the name of its identity from names, if the site still has it
func AlarmEventFromDB(row *sitedb.AlarmEvent, names map[int64]string) *AlarmEvent {
	event := &AlarmEvent{ID: row.ID, IdentityID: row.IdentityID, AlarmType: row.AlarmType, Kind: row.Kind, DurationMs: row.DurationMs, OccurredAt: row.OccurredAt}
	if name, ok := names[row.IdentityID]; ok {
		event.IdentityName = &name
	}
	if row.DetailsJson != nil {
		event.Details = json.RawMessage(*row.DetailsJson)
	}
	return event
}
