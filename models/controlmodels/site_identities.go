package controlmodels

import (
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/s3utils"
)

// SiteIdentity is what the control plane shows of one of a site's identities: who it is and when it was used, never
// its password or TOTP secret
type SiteIdentity struct {
	ID                    int64               `json:"id"`
	Name                  string              `json:"name"`
	Role                  consts.IdentityRole `json:"role"`
	Enabled               bool                `json:"enabled"`
	HasTotp               bool                `json:"has_totp"`
	CreatedAt             int64               `json:"created_at"`
	CreatedByIdentityName string              `json:"created_by_identity_name"`
	UpdatedByIdentityName *string             `json:"updated_by_identity_name"`
	LastSeenAt            *int64              `json:"last_seen_at"`
	LastWriteAt           *int64              `json:"last_write_at"`
}

// SiteIdentityCredentials are an identity's new credentials after a control admin resets them, shown only this once:
// a new password, and the Nightscout token made from it for a device, or a new TOTP secret
type SiteIdentityCredentials struct {
	Name       string  `json:"name"`
	Password   *string `json:"password,omitempty"`
	NSToken    *string `json:"ns_token,omitempty"`
	TotpSecret *string `json:"totp_secret,omitempty"`
}

// SiteIdentityAssume is a link a control admin follows, once and within a minute, to sign in to a site as its identity
type SiteIdentityAssume struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// SitePage is a site's own page in control: its details, the bytes its DB's tables take, the migration its DB is at,
// its identities, and its latest events and errors
type SitePage struct {
	Site       *Site           `json:"site"`
	Migration  *SiteMigration  `json:"migration"`
	Tables     []*SiteTable    `json:"tables"`
	Identities []*SiteIdentity `json:"identities"`
	Events     []*Event        `json:"events"`
	Errors     []*Error        `json:"errors"`
	// BackupVersions are the versions S3 keeps of an unavailable site's backup, newest first, to restore one from
	BackupVersions []s3utils.BackupVersion `json:"backup_versions"`
}

// SiteMigration is the migration a site's DB is at, or for one whose migration failed, the migration that failed, and
// the latest migration, which every DB opened is migrated to
type SiteMigration struct {
	Version uint `json:"version"`
	Latest  uint `json:"latest"`
	Failed  bool `json:"failed"`
}

// SiteTable is a table of a site's DB and the bytes it takes in the file, its indexes with it
type SiteTable struct {
	Name    string `json:"name"`
	Bytes   int64  `json:"bytes"`
	Records int64  `json:"records"`
}

// SiteUsage is a site's storage on its Usage page: its DB's size and limit in KB, and its tables as last measured,
// which are empty when they cannot be
type SiteUsage struct {
	SizeKB  *int64       `json:"size_kb"`
	LimitKB *int64       `json:"limit_kb"`
	// RetentionHotDays is how many days of the site the server keeps as rows. It, LimitKB and MaxWorkflowRecords are
	// the site's control settings in effect, which only a control admin sets.
	RetentionHotDays int `json:"retention_hot_days"`
	// MaxWorkflowRecords is how many records each workflow of the site keeps, the newest: its alarm history
	MaxWorkflowRecords int64 `json:"max_workflow_records"`
	Tables  []*SiteTable `json:"tables"`
}

// HasSecret is whether an encrypted secret is set
func HasSecret(encrypted string) bool {
	return encrypted != ""
}
