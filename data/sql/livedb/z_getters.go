
package livedb

import (
	"nighttroop.t1d.nz/utils/alarms"
)


// GetIdentityID returns the IdentityID value.
func (m Alarm) GetIdentityID() int64 {
	return m.IdentityID
}

// GetType returns the Type value.
func (m Alarm) GetType() alarms.Type {
	return m.Type
}

// GetID returns the ID value.
func (m Connection) GetID() int64 {
	return m.ID
}

// GetIdentityID returns the IdentityID value.
func (m Connection) GetIdentityID() int64 {
	return m.IdentityID
}

