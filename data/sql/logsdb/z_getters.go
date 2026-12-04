
package logsdb


// GetID returns the ID value.
func (m Error) GetID() int64 {
	return m.ID
}

// GetCreatedAt returns the CreatedAt value.
func (m Error) GetCreatedAt() int64 {
	return m.CreatedAt
}

// GetIdentityID returns the IdentityID value.
func (m Error) GetIdentityID() *int64 {
	return m.IdentityID
}

// GetID returns the ID value.
func (m Event) GetID() int64 {
	return m.ID
}

// GetName returns the Name value.
func (m Event) GetName() string {
	return m.Name
}

// GetIdentityID returns the IdentityID value.
func (m Event) GetIdentityID() *int64 {
	return m.IdentityID
}

// GetID returns the ID value.
func (m Log) GetID() int64 {
	return m.ID
}

// SetLevel sets the Level value and returns the updated Log.
func (m *Log) SetLevel(v string) {
	m.Level = v
}

// GetCreatedAt returns the CreatedAt value.
func (m Log) GetCreatedAt() int64 {
	return m.CreatedAt
}

// GetIdentityID returns the IdentityID value.
func (m Log) GetIdentityID() *int64 {
	return m.IdentityID
}

