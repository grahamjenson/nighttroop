
package alarmsdb


// GetIdentityID returns the IdentityID value.
func (m Alarm) GetIdentityID() int64 {
	return m.IdentityID
}

// GetID returns the ID value.
func (m AlarmTransition) GetID() string {
	return m.ID
}

// GetIdentityID returns the IdentityID value.
func (m AlarmTransition) GetIdentityID() int64 {
	return m.IdentityID
}

// GetOccurredAt returns the OccurredAt value.
func (m AlarmTransition) GetOccurredAt() int64 {
	return m.OccurredAt
}

// GetIdentityID returns the IdentityID value.
func (m Snooze) GetIdentityID() int64 {
	return m.IdentityID
}

// GetID returns the ID value.
func (m SnoozeTransition) GetID() string {
	return m.ID
}

// GetIdentityID returns the IdentityID value.
func (m SnoozeTransition) GetIdentityID() int64 {
	return m.IdentityID
}

// GetOccurredAt returns the OccurredAt value.
func (m SnoozeTransition) GetOccurredAt() int64 {
	return m.OccurredAt
}

