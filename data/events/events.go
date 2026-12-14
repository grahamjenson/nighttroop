package events

import (
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Every event on the server is an Event, sent through one SiteBus under its site's ID, or "" when it is about no one
// site: a change to a site's models, such as glucose_reading.created, or something done to a site or the server,
// such as site_created or connector_backfilled. Only the Persisted ones are also kept, in the logs DB's events table.

// Name is what happened in an event
type Name string

const (
	SiteCreated  Name = "site_created"
	SiteDisabled Name = "site_disabled"
	SiteEnabled  Name = "site_enabled"
	SiteDeleted  Name = "site_deleted"
	SiteArchived Name = "site_archived"
	SiteHydrated Name = "site_hydrated"
	// SitePackaged is the site job run for a site now, by a control admin: its days packaged and its device statuses
	// thinned. SiteThinned is a site far over its DB size limit having its device statuses thinned harder.
	SitePackaged Name = "site_packaged"
	SiteThinned  Name = "site_thinned"
	// SiteEmailed is a control admin sending one of the pre-built emails to a site's verified email
	SiteEmailed Name = "site_emailed"
	// SiteDBMadeEmpty is a control admin making an unavailable site's DB again, empty
	SiteDBMadeEmpty Name = "site_db_made_empty"
	SiteDBUploaded  Name = "site_db_uploaded"
	// SiteVersionRestored is a control admin restoring an unavailable site from a version of its backup they picked
	SiteVersionRestored Name = "site_version_restored"
	SitesBackedUp       Name = "sites_backed_up"
	ConnectorTurnedOff  Name = "connector_turned_off"
	// SiteDBMissing is a live site's DB file missing at start, restored from its backup or left out
	SiteDBMissing Name = "site_db_missing"
	// SiteAdminRecovered is the site's backup key being used to give its admin new credentials
	SiteAdminRecovered    Name = "site_admin_recovered"
	ConnectorBackfilled   Name = "connector_backfilled"
	ConnectorRecordsAdded Name = "connector_records_added"
	// SiteTimezoneChanged is a site's own timezone changing, its Attributes the timezone it was and is
	SiteTimezoneChanged Name = "site_timezone_changed"
	// SiteWeekStartChanged is a site's own week start day changing, its Attributes the day it was and is
	SiteWeekStartChanged Name = "site_week_start_changed"
	// Alarm is an identity's alarms after a check that changed them, its Attributes an alarms.Checked
	Alarm Name = "alarm"
	// AlarmCreated, AlarmSnoozed and AlarmDeleted are an identity's alarm becoming active, being snoozed, and stopping
	// being active, kept so when each happened can be seen, as the live DB's alarms are not
	AlarmCreated Name = "alarm_created"
	AlarmSnoozed Name = "alarm_snoozed"
	AlarmDeleted Name = "alarm_deleted"
	// IdentityCredentialsChanged is an identity getting a new password or TOTP, which refuses its JWTs issued before
	IdentityCredentialsChanged Name = "identity_credentials_changed"
	// SignedIn and SignInFailed are a sign in to a site, or to the control site, and one refused, with where from
	SignedIn     Name = "signed_in"
	SignInFailed Name = "sign_in_failed"
	// SignedInByControl is a control admin signing in to a site as one of its identities, from the site's details
	SignedInByControl Name = "signed_in_by_control"
	// SiteDBDownloadedByControl is a control admin downloading a copy of a site's DB, from the site's page
	SiteDBDownloadedByControl Name = "site_db_downloaded_by_control"
	// ResourceHigh and ResourceRecovered are one of the server's resources going over its alert level and coming
	// back under it, their Attributes a config.ResourceLevel
	ResourceHigh      Name = "resource_high"
	ResourceRecovered Name = "resource_recovered"
	// KeySetPromoted is a control admin making a generation of keys the primary, its Attributes the one it was and is
	KeySetPromoted Name = "key_set_promoted"
	// SiteControlSettingsChanged is a control admin changing a site's control settings, its Attributes those before and after
	SiteControlSettingsChanged Name = "site_control_settings_changed"
	// KeySetMigrated is a move of the stored secrets to the primary generation of keys ending, its Attributes a
	// security.KeyMigration
	KeySetMigrated Name = "key_set_migrated"
)

// Persisted are the events kept in the logs DB. A model change is not, as the site's DB row is its record.
var Persisted = []Name{SiteCreated, SiteDisabled, SiteEnabled, SiteDeleted, SiteArchived, SiteHydrated, SitePackaged, SiteThinned, SiteEmailed, SiteDBMadeEmpty, SiteDBUploaded, SiteVersionRestored, SiteDBMissing, SitesBackedUp,
	SiteAdminRecovered, IdentityCredentialsChanged, ConnectorTurnedOff, ConnectorBackfilled, ConnectorRecordsAdded, SiteTimezoneChanged, SiteWeekStartChanged, AlarmCreated, AlarmSnoozed, AlarmDeleted, SignedIn, SignInFailed, SignedInByControl, SiteDBDownloadedByControl, ResourceHigh, ResourceRecovered, KeySetPromoted, KeySetMigrated, SiteControlSettingsChanged}

// PersistedNames are the persisted events' names, to pick from
func PersistedNames() []string {
	names := make([]string, len(Persisted))
	for i, name := range Persisted {
		names[i] = string(name)
	}
	return names
}

// Action is what happened to a model in a model change
type Action string

const (
	Created Action = "created"
	Updated Action = "updated"
	Deleted Action = "deleted"
)

// Event is something that happened on the server
type Event struct {
	Name   Name
	SiteID string
	// Attributes are what else is known about it, kept as JSON when it is persisted
	Attributes any
	StartedAt  time.Time
	// FinishedAt is when an event that took time finished
	FinishedAt *time.Time
	// Action and Model are a model change's, published once it is committed. Model is the sitedb row as stored, e.g.
	// *sitedb.GlucoseReading or *sitedb.EventGroupsBundle; a deleted model is the row as it was before.
	Action Action
	Model  any
}

// IsPersisted is whether the event is kept in the logs DB
func (e Event) IsPersisted() bool {
	return slices.Contains(Persisted, e.Name)
}

// ModelChange is the event of a committed change to one of a site's models, named for the model and the action, as
// glucose_reading.created
func ModelChange(siteID string, action Action, model any) Event {
	name := "model"
	if t := reflect.TypeOf(model); t != nil {
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		name = snakeCase(t.Name())
	}
	return Event{Name: Name(name + "." + string(action)), SiteID: siteID, StartedAt: time.Now(), Action: action, Model: model}
}

// snakeCase is a Go type's name as words joined by underscores, as glucose_reading for GlucoseReading
func snakeCase(name string) string {
	var b strings.Builder
	for i, r := range name {
		if unicode.IsUpper(r) && i > 0 {
			b.WriteByte('_')
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// SiteBus is every event, subscribed to by site ID
type SiteBus = Bus[string, Event]

func NewSiteBus() *SiteBus { return NewBus[string, Event]() }
