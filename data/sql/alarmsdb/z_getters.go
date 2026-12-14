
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

// GetID returns the ID value.
func (m SiteBanner) GetID() int64 {
	return m.ID
}

// SetLevel sets the Level value and returns the updated SiteBanner.
func (m *SiteBanner) SetLevel(v string) {
	m.Level = v
}

// GetCreatedByIdentityName returns the CreatedByIdentityName value.
func (m SiteBanner) GetCreatedByIdentityName() string {
	return m.CreatedByIdentityName
}

// GetCreatedAt returns the CreatedAt value.
func (m SiteBanner) GetCreatedAt() int64 {
	return m.CreatedAt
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

// GetName returns the Name value.
func (m SqliteSequence) GetName() interface{} {
	return m.Name
}

