
package jobsdb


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

