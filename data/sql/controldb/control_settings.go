package controldb

import (
	"encoding/json"
	"errors"
	"time"

	"nighttroop.t1d.nz/data/retention"
	"nighttroop.t1d.nz/utils/config"
)

const (
	// DefaultMaxDBSizeKB is a site's DB size limit, 20 MB, unless a control admin set another for it
	DefaultMaxDBSizeKB int64 = 20480
	// MinMaxDBSizeKB and MaxMaxDBSizeKB are the least and the most a site's DB size limit can be set to: 1 MB, as a
	// new site's empty DB is under it, and 1 GB, as the server copies a site's whole DB for each backup and refuses
	// its writes only at WritesRefusedSizeFactor times its limit
	MinMaxDBSizeKB, MaxMaxDBSizeKB int64 = 1024, 1 << 20
	// MaxRetentionHotDays is the most hot days a site can be set to, 10 years: more is a typing mistake
	MaxRetentionHotDays = 3650
	// DefaultMaxWorkflowRecords is how many records a workflow of a site keeps, the newest, unless a control admin set
	// another for the site, so one that stays open and moves each minute keeps 7 days of them, not the 129600 of 90
	// days. The records are the alarm history that the pages read for 90 days (AlarmTransitions), so it is more than
	// any alarm writes in that time but an urgent one that repeats each 5 minutes and does not clear for 35 days: an
	// alarm that repeats each 15 minutes writes 8640. A record of an alarm is about 1 KB, so a workflow keeps about
	// 15 MB of them. No step reads a record, and a replay of them (workflow.Replay) needs the snapshot from before the
	// oldest, which is only the start of a workflow that still has each record.
	DefaultMaxWorkflowRecords int64 = 10_000
	// MinMaxWorkflowRecords and MaxMaxWorkflowRecords are the least and the most records a site's workflows can be set
	// to keep: 100, which is what one step deletes and 8 hours of an alarm that repeats each 5 minutes, and 100,000,
	// about 150 MB of one workflow, as a workflow that moves each minute writes 129600 in the 90 days a record is kept
	MinMaxWorkflowRecords, MaxMaxWorkflowRecords int64 = 100, 100_000
)

// ErrMaxDBSizeKB, ErrRetentionHotDays and ErrMaxWorkflowRecords are a control setting outside its bounds
var (
	ErrMaxDBSizeKB        = errors.New("the DB size limit is outside its bounds")
	ErrRetentionHotDays   = errors.New("the hot days are outside their bounds")
	ErrMaxWorkflowRecords = errors.New("the workflow records are outside their bounds")
)

// ControlSettings are what a control admin sets for one site, sites.control_settings_json. The site's people see them
// and cannot change them. A field that is nil is not set: the site has the server's default. A new control setting is
// a new field here with its JSON name, never a new column, and a field is never renamed or retyped.
type ControlSettings struct {
	// MaxDbSizeKb is the site's DB size limit, in KB. The default is DefaultMaxDBSizeKB.
	MaxDbSizeKb *int64 `json:"max_db_size_kb"`
	// RetentionHotDays is how many days of the site are kept as rows. The default is RETENTION_HOT_DAYS.
	RetentionHotDays *int `json:"retention_hot_days"`
	// RetentionColdBefore is a time, in ms, the server sets when the hot days are raised: the days before it stay
	// read from cold days, as their rows were deleted while the site had fewer hot days. No one sets it.
	RetentionColdBefore *int64 `json:"retention_cold_before"`
	// MaxWorkflowRecords is how many records each workflow of the site keeps, the newest. The default is
	// DefaultMaxWorkflowRecords.
	MaxWorkflowRecords *int64 `json:"max_workflow_records"`
	// later are the keys this release does not know, as a later release stored them: they are stored again as they are
	later map[string]json.RawMessage
}

// ParseControlSettings reads sites.control_settings_json. A key it does not know is kept, not refused.
func ParseControlSettings(raw string) (ControlSettings, error) {
	type known ControlSettings
	var settings known
	if err := json.Unmarshal([]byte(raw), &settings); err != nil {
		return ControlSettings{}, err
	}
	err := json.Unmarshal([]byte(raw), &settings.later)
	for _, name := range []string{"max_db_size_kb", "retention_hot_days", "retention_cold_before", "max_workflow_records"} {
		delete(settings.later, name)
	}
	return ControlSettings(settings), err
}

// Stored is the settings as sites.control_settings_json holds them: each one that is set, and the keys of a later release
func (s ControlSettings) Stored() string {
	doc := map[string]any{}
	for name, value := range s.later {
		doc[name] = value
	}
	if s.MaxDbSizeKb != nil {
		doc["max_db_size_kb"] = *s.MaxDbSizeKb
	}
	if s.RetentionHotDays != nil {
		doc["retention_hot_days"] = *s.RetentionHotDays
	}
	if s.RetentionColdBefore != nil {
		doc["retention_cold_before"] = *s.RetentionColdBefore
	}
	if s.MaxWorkflowRecords != nil {
		doc["max_workflow_records"] = *s.MaxWorkflowRecords
	}
	stored, _ := json.Marshal(doc)
	return string(stored)
}

// Validate is ErrMaxDBSizeKB, ErrRetentionHotDays or ErrMaxWorkflowRecords when a setting that is set is outside its bounds
func (s ControlSettings) Validate() error {
	if s.MaxDbSizeKb != nil && (*s.MaxDbSizeKb < MinMaxDBSizeKB || *s.MaxDbSizeKb > MaxMaxDBSizeKB) {
		return ErrMaxDBSizeKB
	}
	if s.RetentionHotDays != nil && (*s.RetentionHotDays < retention.MinHotDays || *s.RetentionHotDays > MaxRetentionHotDays) {
		return ErrRetentionHotDays
	}
	if s.MaxWorkflowRecords != nil && (*s.MaxWorkflowRecords < MinMaxWorkflowRecords || *s.MaxWorkflowRecords > MaxMaxWorkflowRecords) {
		return ErrMaxWorkflowRecords
	}
	return nil
}

// WorkflowRecords is how many records each workflow of the site keeps in effect: the site's, or the default
func (s ControlSettings) WorkflowRecords() int64 {
	if s.MaxWorkflowRecords != nil {
		return *s.MaxWorkflowRecords
	}
	return DefaultMaxWorkflowRecords
}

// MaxDBSizeKB is the DB size limit in effect: the site's, or the default
func (s ControlSettings) MaxDBSizeKB() int64 {
	if s.MaxDbSizeKb != nil {
		return *s.MaxDbSizeKb
	}
	return DefaultMaxDBSizeKB
}

// HotDays is the hot days in effect: the site's, or the server's (RETENTION_HOT_DAYS)
func (s ControlSettings) HotDays(cfg *config.ServerConfig) int {
	if s.RetentionHotDays != nil {
		return *s.RetentionHotDays
	}
	if cfg == nil {
		return retention.DefaultHotDays
	}
	return cfg.RetentionHotDays
}

// HotSince is the start of the site's oldest hot day at now: the one time both the rows before it are deleted from,
// once packaged, and the days before it are read from cold days, so the two never differ. It is never before
// RetentionColdBefore.
func (s ControlSettings) HotSince(now time.Time, cfg *config.ServerConfig) time.Time {
	hot := retention.HotSince(now, s.HotDays(cfg))
	if s.RetentionColdBefore != nil && hot.UnixMilli() < *s.RetentionColdBefore {
		return time.UnixMilli(*s.RetentionColdBefore).UTC()
	}
	return hot
}

// ReplacingAt is the settings to store when they replace was at now. With more hot days than before, the rows older
// than the hot days before may be deleted, so those days stay read from cold days: RetentionColdBefore is the start
// of the hot days before, and a day more, as a packaging run that read the site before the change can end after
// midnight. It is dropped once the hot days start after it. The keys of a later release stay.
func (s ControlSettings) ReplacingAt(was ControlSettings, now time.Time, cfg *config.ServerConfig) ControlSettings {
	s.later, s.RetentionColdBefore = was.later, was.RetentionColdBefore
	if s.HotDays(cfg) > was.HotDays(cfg) {
		s.RetentionColdBefore = new(was.HotSince(now.Add(24*time.Hour), cfg).UnixMilli())
	}
	if s.RetentionColdBefore != nil && *s.RetentionColdBefore <= retention.HotSince(now, s.HotDays(cfg)).UnixMilli() {
		s.RetentionColdBefore = nil
	}
	return s
}

// ControlSettings are the site's control settings, or none set when its row cannot be read
func (s *Site) ControlSettings() ControlSettings {
	if s == nil {
		return ControlSettings{}
	}
	settings, _ := ParseControlSettings(s.ControlSettingsJson)
	return settings
}

// MaxDBSizeKB is the site's DB size limit in effect
func (s *Site) MaxDBSizeKB() int64 { return s.ControlSettings().MaxDBSizeKB() }

// HotSince is the start of the site's oldest hot day at now (ControlSettings.HotSince)
func (s *Site) HotSince(now time.Time, cfg *config.ServerConfig) time.Time {
	return s.ControlSettings().HotSince(now, cfg)
}
