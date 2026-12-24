
package workflowdb


// GetID returns the ID value.
func (m Job) GetID() int64 {
	return m.ID
}

// GetCreatedAt returns the CreatedAt value.
func (m Job) GetCreatedAt() int64 {
	return m.CreatedAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m Job) GetUpdatedAt() int64 {
	return m.UpdatedAt
}

// GetCreatedAt returns the CreatedAt value.
func (m JobStatsDaily) GetCreatedAt() int64 {
	return m.CreatedAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m JobStatsDaily) GetUpdatedAt() int64 {
	return m.UpdatedAt
}

// GetName returns the Name value.
func (m SqliteSequence) GetName() interface{} {
	return m.Name
}

// GetID returns the ID value.
func (m Workflow) GetID() string {
	return m.ID
}

// GetIdentityID returns the IdentityID value.
func (m Workflow) GetIdentityID() int64 {
	return m.IdentityID
}

// GetSubject returns the Subject value.
func (m Workflow) GetSubject() string {
	return m.Subject
}

// GetUpdatedAt returns the UpdatedAt value.
func (m Workflow) GetUpdatedAt() int64 {
	return m.UpdatedAt
}

// GetName returns the Name value.
func (m WorkflowEffect) GetName() string {
	return m.Name
}

// GetOccurredAt returns the OccurredAt value.
func (m WorkflowEffect) GetOccurredAt() int64 {
	return m.OccurredAt
}

// GetID returns the ID value.
func (m WorkflowEvent) GetID() int64 {
	return m.ID
}

// GetEvent returns the Event value.
func (m WorkflowEvent) GetEvent() string {
	return m.Event
}

// GetOccurredAt returns the OccurredAt value.
func (m WorkflowEvent) GetOccurredAt() int64 {
	return m.OccurredAt
}

// GetOccurredAt returns the OccurredAt value.
func (m WorkflowRecord) GetOccurredAt() int64 {
	return m.OccurredAt
}

