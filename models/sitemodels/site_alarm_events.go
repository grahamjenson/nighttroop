package sitemodels

import (
	"encoding/json"

	"nighttroop.t1d.nz/data/sql/sitedb"
)

// AlarmEvent is one thing that happened to an identity's alarm: it was active or snoozed, from when it occurred for
// its duration, or it was pushed to a device, with its details as they were recorded. An active alarm with no
// duration has not stopped yet.
type AlarmEvent struct {
	ID           string          `json:"id"`
	IdentityID   int64           `json:"identity_id"`
	IdentityName *string         `json:"identity_name"`
	AlarmType    string          `json:"alarm_type"`
	Kind         string          `json:"kind"`
	Details      json.RawMessage `json:"details"`
	OccurredAt   int64           `json:"occurred_at"`
	DurationMs   *int64          `json:"duration_ms"`
}

// AlarmEventFromDB is the alarm event of a row, with the name of its identity from names, if the site still has it
func AlarmEventFromDB(row *sitedb.AlarmEvent, names map[int64]string) *AlarmEvent {
	event := &AlarmEvent{ID: row.ID, IdentityID: row.IdentityID, AlarmType: row.AlarmType, Kind: row.Kind, OccurredAt: row.OccurredAt, DurationMs: row.DurationMs}
	if name, ok := names[row.IdentityID]; ok {
		event.IdentityName = &name
	}
	if row.DetailsJson != nil {
		event.Details = json.RawMessage(*row.DetailsJson)
	}
	return event
}
