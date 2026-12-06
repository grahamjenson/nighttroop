
package controldb

import (
	"nighttroop.t1d.nz/utils/consts"
)


// GetID returns the ID value.
func (m ControlIdentity) GetID() int64 {
	return m.ID
}

// GetName returns the Name value.
func (m ControlIdentity) GetName() string {
	return m.Name
}

// GetCreatedAt returns the CreatedAt value.
func (m ControlIdentity) GetCreatedAt() int64 {
	return m.CreatedAt
}

// GetCreatedByIdentityName returns the CreatedByIdentityName value.
func (m ControlIdentity) GetCreatedByIdentityName() string {
	return m.CreatedByIdentityName
}

// GetDeletedAt returns the DeletedAt value.
func (m ControlIdentity) GetDeletedAt() *int64 {
	return m.DeletedAt
}

// GetCredentialsChangedAt returns the CredentialsChangedAt value.
func (m ControlIdentity) GetCredentialsChangedAt() int64 {
	return m.CredentialsChangedAt
}

// GetID returns the ID value.
func (m Passkey) GetID() int64 {
	return m.ID
}

// GetIdentityID returns the IdentityID value.
func (m Passkey) GetIdentityID() *int64 {
	return m.IdentityID
}

// GetCreatedAt returns the CreatedAt value.
func (m Passkey) GetCreatedAt() int64 {
	return m.CreatedAt
}

// GetID returns the ID value.
func (m PushCredential) GetID() int64 {
	return m.ID
}

// GetName returns the Name value.
func (m PushCredential) GetName() string {
	return m.Name
}

// GetCreatedAt returns the CreatedAt value.
func (m PushCredential) GetCreatedAt() int64 {
	return m.CreatedAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m PushCredential) GetUpdatedAt() int64 {
	return m.UpdatedAt
}

// GetCreatedByIdentityName returns the CreatedByIdentityName value.
func (m PushCredential) GetCreatedByIdentityName() string {
	return m.CreatedByIdentityName
}

// GetID returns the ID value.
func (m PushRegistration) GetID() int64 {
	return m.ID
}

// GetIdentityID returns the IdentityID value.
func (m PushRegistration) GetIdentityID() int64 {
	return m.IdentityID
}

// GetApp returns the App value.
func (m PushRegistration) GetApp() consts.PushApp {
	return m.App
}

// GetCreatedAt returns the CreatedAt value.
func (m PushRegistration) GetCreatedAt() int64 {
	return m.CreatedAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m PushRegistration) GetUpdatedAt() int64 {
	return m.UpdatedAt
}

// GetID returns the ID value.
func (m ServerSetting) GetID() int64 {
	return m.ID
}

// GetUpdatedAt returns the UpdatedAt value.
func (m ServerSetting) GetUpdatedAt() *int64 {
	return m.UpdatedAt
}

// GetID returns the ID value.
func (m Site) GetID() string {
	return m.ID
}

// GetCreatedAt returns the CreatedAt value.
func (m Site) GetCreatedAt() int64 {
	return m.CreatedAt
}

// GetDeletedAt returns the DeletedAt value.
func (m Site) GetDeletedAt() *int64 {
	return m.DeletedAt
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

// GetType returns the Type value.
func (m SiteConnector) GetType() consts.ConnectorType {
	return m.Type
}

// GetCreatedAt returns the CreatedAt value.
func (m SiteConnector) GetCreatedAt() int64 {
	return m.CreatedAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m SiteConnector) GetUpdatedAt() int64 {
	return m.UpdatedAt
}

// GetID returns the ID value.
func (m SiteIdentity) GetID() int64 {
	return m.ID
}

// GetName returns the Name value.
func (m SiteIdentity) GetName() string {
	return m.Name
}

// GetCreatedAt returns the CreatedAt value.
func (m SiteIdentity) GetCreatedAt() int64 {
	return m.CreatedAt
}

// GetCreatedByIdentityName returns the CreatedByIdentityName value.
func (m SiteIdentity) GetCreatedByIdentityName() string {
	return m.CreatedByIdentityName
}

// GetCredentialsChangedAt returns the CredentialsChangedAt value.
func (m SiteIdentity) GetCredentialsChangedAt() int64 {
	return m.CredentialsChangedAt
}

// GetName returns the Name value.
func (m SqliteSequence) GetName() interface{} {
	return m.Name
}

