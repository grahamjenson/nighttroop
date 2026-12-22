package controlmodels

import (
	"time"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/sitelife"
)

// Site is what the control API shows of a site: its state and activity, not its settings or data
type Site struct {
	ID                string `json:"id"`
	State             string `json:"state"`
	// ControlSettings are what a control admin set for the site, each null when not set, which is the server's
	// default: for retention_hot_days, RETENTION_HOT_DAYS. MaxDbSizeKb is its DB size limit in effect.
	ControlSettings controldb.ControlSettings `json:"control_settings"`
	MaxDbSizeKb     int64                     `json:"max_db_size_kb"`
	EstimatedDbSizeKb *int64 `json:"estimated_db_size_kb"`
	// AbuseScore is how much the site may abuse the server, from 0 to 1, as the resource check last scored it
	AbuseScore float64 `json:"abuse_score"`
	CreatedAt         int64  `json:"created_at"`
	LastSeenAt        *int64 `json:"last_seen_at"`
	LastWriteAt       *int64 `json:"last_write_at"`
	DisabledAt        *int64 `json:"disabled_at"`
	ArchivedAt        *int64 `json:"archived_at"`
	DeletedAt         *int64 `json:"deleted_at"`
	// EmailVerifiedAt is when the site's admin verified its email, nil with none. The address is not in the model.
	EmailVerifiedAt *int64 `json:"email_verified_at"`

	// BackedUpAt is when the site's backup copy was last made, BackupSizeKb that copy's size on disk, and
	// BackupUploadedAt when it was last uploaded to S3
	BackedUpAt       *int64 `json:"backed_up_at"`
	BackupSizeKb     *int64 `json:"backup_size_kb"`
	BackupUploadedAt *int64 `json:"backup_uploaded_at"`
}

// Inactive is whether the site has not been written to, or not been seen, in the days before now; one never written
// to or seen counts from when it was made
func (s *Site) Inactive(days int, now time.Time) bool {
	cutoff := now.AddDate(0, 0, -days).UnixMilli()
	lastWrite, lastSeen := s.CreatedAt, s.CreatedAt
	if s.LastWriteAt != nil {
		lastWrite = *s.LastWriteAt
	}
	if s.LastSeenAt != nil {
		lastSeen = *s.LastSeenAt
	}
	return lastWrite <= cutoff || lastSeen <= cutoff
}

// Can is nil if the site's state allows the move (sitelife.States), else why not
func (s *Site) Can(move string) error { return sitelife.States.Can(s.State, move) }

// Served is whether the site's pages and APIs answer in its state, as they do while it is live
func (s *Site) Served() bool { return sitelife.States.Has(s.State, "served") }

// DBHere is whether the site's DB is on this server in its state, as it is while live or disabled
func (s *Site) DBHere() bool { return sitelife.States.Has(s.State, "db_here") }

// Oversized is whether the site's DB, while it is kept here, is over its size limit, so it can be packaged
func (s *Site) Oversized() bool {
	return s.DBHere() && controldb.StorageStates.Has(controldb.StorageState(s.EstimatedDbSizeKb, s.MaxDbSizeKb), "over_limit")
}

// AbuseLevel is the level of the site's abuse score
func (s *Site) AbuseLevel() controldb.AbuseLevel { return controldb.AbuseLevelOf(s.AbuseScore) }
