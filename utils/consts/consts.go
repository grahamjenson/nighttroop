package consts

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"
)

// Version is the release the server was built from, which the image's build sets (the Dockerfile's VERSION)
var Version = "dev"

type ServerMode string

const (
	Production  ServerMode = "prod"
	Development ServerMode = "dev"
	Test        ServerMode = "test"
	// Staging runs like production, but sets up its control admin from its config, so wiping its data needs no setup
	Staging ServerMode = "staging"
)

func (mode ServerMode) Normalize() (ServerMode, error) {
	switch strings.ToLower(string(mode)) {
	case "prod", "production":
		return Production, nil
	case "dev", "development":
		return Development, nil
	case "test":
		return Test, nil
	case "staging":
		return Staging, nil
	default:
		return "", fmt.Errorf("unknown server mode: %s", mode)
	}
}

const FIRST_ADMIN_NAME = "admin"
const FIRST_PWD_NAME = "pwd_phone"
const FIRST_READ_ONLY_NAME = "read_only"

const CONTROL_IDENTITY_SUBDOMAIN = "control"

// AAPSClient is the client of a device AAPS pairs as a client, reading and writing, through Nightscout's subjects
const AAPSClient = "aapsclient"

// MGDLClients are the Nightscout clients a device can be added for that need glucose in mg/dL, so a device added for
// one has its own units set to mg/dL whatever the site's. Any other device, "other", follows the site.
var MGDLClients = []string{"aaps", AAPSClient, "trio", "loop", "xdrip", "xdrip4ios", "sugarpixel", "t1dcarer"}

type ControlRole string

const (
	ControlRoleAdmin ControlRole = "admin"
	ControlRoleRead  ControlRole = "read"
)

// User Roles
type IdentityRole string

// The identity roles of a site. What each may do is decided only in utils/can, whose permission matrix test
// (utils/can/permissions_test.go) lists every role against every check.
const (
	// IdentityRoleAdmin signs in to the website with a password and TOTP, and administers the site
	IdentityRoleAdmin IdentityRole = "admin"
	// IdentityRoleUser signs in to the website with a password, and a TOTP code if it has one set, and reads and changes
	// the site's data
	IdentityRoleUser IdentityRole = "user"
	// IdentityRoleUserReadOnly does not sign in to the website: it reads the site's data with its Nightscout token
	IdentityRoleUserReadOnly IdentityRole = "user_readonly"
	// IdentityRoleClinician signs in to the website with a password, and sees only the printable report
	IdentityRoleClinician IdentityRole = "clinician"
	// IdentityRoleDevicePWDPhone is the PWD's (person with diabetes) phone, which runs the loop and uploads the site's
	// data with its Nightscout token
	IdentityRoleDevicePWDPhone IdentityRole = "device_pwd_phone"
	// IdentityRoleDeviceRead is a follower's app, or an AAPS client, which reads the site's data with its Nightscout token
	IdentityRoleDeviceRead IdentityRole = "device_read"
	// IdentityRoleDeviceReadWrite is a carer's app (Caregiver), which reads the site's data and changes its treatments
	// with its Nightscout token
	IdentityRoleDeviceReadWrite IdentityRole = "device_read_write"
)

// IdentityRoles are every role an identity of a site can have. The control DB does not list them, so the code does:
// a role that is not one of these is not stored (data/db CreateSiteIdentity) and can do nothing (utils/can).
var IdentityRoles = []IdentityRole{IdentityRoleAdmin, IdentityRoleUser, IdentityRoleUserReadOnly, IdentityRoleClinician,
	IdentityRoleDevicePWDPhone, IdentityRoleDeviceRead, IdentityRoleDeviceReadWrite}

// Known is whether the role is one the code knows
func (i IdentityRole) Known() bool { return slices.Contains(IdentityRoles, i) }

type IdentityType string

const (
	IdentityTypeAdmin  IdentityType = "admin"
	IdentityTypeUser   IdentityType = "user"
	IdentityTypeDevice IdentityType = "device"
)

func (i IdentityRole) GetType() IdentityType {
	switch i {
	case IdentityRoleAdmin:
		return IdentityTypeAdmin
	case IdentityRoleUser, IdentityRoleUserReadOnly, IdentityRoleClinician:
		return IdentityTypeUser
	case IdentityRoleDevicePWDPhone, IdentityRoleDeviceRead, IdentityRoleDeviceReadWrite:
		return IdentityTypeDevice
	default:
		slog.Warn("Unknown identity role type", "role", i)
		return IdentityTypeUser
	}
}

// What each role can do is in utils/can

/// Some reusable ENVARS

const KEY_SETS_ENV_KEY = "KEY_SETS"

// KEY_SET_ENV_PREFIX starts the name of each variable that adds a generation of keys, as KEY_SET_2027A
const KEY_SET_ENV_PREFIX = "KEY_SET_"

/// Connector Types

type DexcomRegion string

const (
	DexcomRegionUS    DexcomRegion = "USA"
	DexcomRegionOther DexcomRegion = "OTHER"
)

// DexcomRegions are the regions a Dexcom connector is saved with: its US host, or the one outside the US
var DexcomRegions = []string{"US", "OUS"}

func NewDexcomRegionFromString(s string) DexcomRegion {
	switch s {
	case "US":
		return DexcomRegionUS
	case "OUS":
		return DexcomRegionOther
	case "USA":
		return DexcomRegionUS
	case "OTHER":
		return DexcomRegionOther
	case "INT":
		return DexcomRegionOther
	case "on":
		return DexcomRegionUS
	case "off":
		return DexcomRegionOther
	case "":
		return DexcomRegionOther
	default:
		slog.Error("Invalid Dexcom region provided", "dex_region", s)
		return DexcomRegionOther // Default to OTHER if invalid, but log the error
	}
}

// LibreRegion is a LibreLinkUp region, each with its own API host
type LibreRegion struct{ Code, Name string }

// LibreRegionGlobal is the default host, which tells a login to use the account's own region
const LibreRegionGlobal = "GLOBAL"

// LibreRegions are the only regions a Libre connector calls, so a sync never goes to a host a user or upstream chose
var LibreRegions = []LibreRegion{
	{LibreRegionGlobal, "Global"}, {"AE", "United Arab Emirates"}, {"AP", "Asia Pacific"}, {"AU", "Australia"},
	{"CA", "Canada"}, {"DE", "Germany"}, {"EU", "Europe"}, {"EU2", "Europe 2"}, {"FR", "France"},
	{"JP", "Japan"}, {"LA", "Latin America"}, {"US", "United States"},
}

// IsLibreRegion is whether the code is one of LibreRegions
func IsLibreRegion(code string) bool {
	return slices.ContainsFunc(LibreRegions, func(r LibreRegion) bool { return r.Code == code })
}

type ConnectorType string

const (
	ConnectorTypeNightscout ConnectorType = "nightscout"
	ConnectorTypeDexcom     ConnectorType = "dexcom"
	ConnectorTypeLibre      ConnectorType = "libre"
	ConnectorTypeVirtual    ConnectorType = "virtual"
)

// ConnectorTypes are every type a connector can have. The control DB does not list them, so the code does.
var ConnectorTypes = []ConnectorType{ConnectorTypeNightscout, ConnectorTypeDexcom, ConnectorTypeLibre, ConnectorTypeVirtual}

// Known is whether the type is one the code knows
func (c ConnectorType) Known() bool { return slices.Contains(ConnectorTypes, c) }

// NewConnectorTypeFromString is the connector type of a name, and an error for one the code does not know: what a
// connector is made with, so none is stored with another
func NewConnectorTypeFromString(s string) (ConnectorType, error) {
	if !ConnectorType(s).Known() {
		slog.Error("Invalid connector type provided", "connector_type", s)
		return "", fmt.Errorf("invalid connector type: %s", s)
	}
	return ConnectorType(s), nil
}

// The loop apps whose settings loop_settings keeps (LoopApps), the record each sends them in (LoopSettingsSources),
// and the loops a device status's loop status is of (LoopNames, device_reports.loop_name). The site DB lists none of
// them, so the code does, and a new loop app needs no migration: a row is written only with one of these
// (nscollections recordLoopSettings, setOpenAPSColumns and setLoopColumns).
const (
	LoopAppLoop                  = "loop"
	LoopAppTrio                  = "trio"
	LoopAppAAPS                  = "aaps"
	LoopSettingsFromProfile      = "profile"
	LoopSettingsFromDeviceStatus = "devicestatus"
	LoopNameOpenAPS              = "openaps"
	LoopNameLoop                 = "loop"
)

var (
	LoopApps            = []string{LoopAppLoop, LoopAppTrio, LoopAppAAPS}
	LoopSettingsSources = []string{LoopSettingsFromProfile, LoopSettingsFromDeviceStatus}
	LoopNames           = []string{LoopNameOpenAPS, LoopNameLoop}
)

// ReadingType is what a glucose reading is of (glucose_readings.reading_type)
type ReadingType string

const (
	// ReadingTypeSGV is a CGM's reading
	ReadingTypeSGV ReadingType = "sgv"
	// ReadingTypeMBG is a meter's reading
	ReadingTypeMBG ReadingType = "mbg"
	// ReadingTypeTreatment is the glucose of a Nightscout treatment, which is the treatment's and not an entry
	ReadingTypeTreatment ReadingType = "treatment"
)

// ReadingTypes are every type a glucose reading can have. The site DB does not list them, so the code does: a reading
// of another type is not stored (CheckReadingType), and one stored all the same is never read as glucose.
var ReadingTypes = []ReadingType{ReadingTypeSGV, ReadingTypeMBG, ReadingTypeTreatment}

// Known is whether the type is one the code knows
func (r ReadingType) Known() bool { return slices.Contains(ReadingTypes, r) }

// CheckReadingType is an error for a reading type the code does not know: what each writer of a glucose reading
// checks its type with, so none is stored with another
func CheckReadingType(readingType string) error {
	if !ReadingType(readingType).Known() {
		return fmt.Errorf("cannot keep a glucose reading of the unknown type %q", readingType)
	}
	return nil
}

// PushProvider is the service a push is sent through. The control DB does not list them: push.Check and
// push.CheckRegistration refuse one that is not one of these, and push.Send sends through no other.
type PushProvider string

const (
	PushProviderAPNs PushProvider = "apns" // Apple's, to iOS apps
	PushProviderFCM  PushProvider = "fcm"  // Firebase's, to Android apps
)

// PushApp is an app pushes can be sent to, which decides what a push to it says
type PushApp string

const (
	PushAppLoop       PushApp = "loop"
	PushAppTrio       PushApp = "trio"
	PushAppLoopFollow PushApp = "loopfollow"
	PushAppT1DCarer   PushApp = "t1dcarer"
)

// PushApps are every app pushes can be sent to
var PushApps = []PushApp{PushAppLoop, PushAppTrio, PushAppLoopFollow, PushAppT1DCarer}

// pushAppNames name the apps as their users know them
var pushAppNames = map[PushApp]string{PushAppLoop: "Loop", PushAppTrio: "Trio", PushAppLoopFollow: "LoopFollow", PushAppT1DCarer: "T1D Carer"}

// Name is the app as its users know it, for a page, or as it is stored when it is none of PushApps
func (a PushApp) Name() string {
	if name, ok := pushAppNames[a]; ok {
		return name
	}
	return string(a)
}

// AlarmPushApps are the apps an identity's alarms are pushed to: those that follow a site and show a push as a
// notification. Loop and Trio are not, as they read a push as a remote command.
var AlarmPushApps = []PushApp{PushAppLoopFollow, PushAppT1DCarer}

const PASSWORD_GARBAGE_VALUE = "********"

// MaxBatchRecords caps the records in one socket dbAdd, and is how many records of a v1 batch POST cost one write
const MaxBatchRecords = 100

// MaxV1BatchRecords caps the records in one v1 batch POST: Loop sends up to 1000 and Juggluco up to 5000 after a
// backlog, sending the same batch again until it is accepted
const MaxV1BatchRecords = 5000

// MaxProfilesPerStore caps the profiles in one profile store, far above any real set of presets
const MaxProfilesPerStore = 20

// ProfilesDefaultCount is how many profile stores a v1 profile search gives with no count, Nightscout's
// PROFILES_DEFAULT_COUNT
const ProfilesDefaultCount = 10

// EntriesDefaultCount is how many readings a v1 search gives with no count, Nightscout's ENTRIES_DEFAULT_COUNT
const EntriesDefaultCount = 10

// DeviceStatusDefaultCount is how many device statuses a v1 search gives with no count, as Nightscout gives
const DeviceStatusDefaultCount = 10

// TreatmentsDefaultCount is how many treatments a v1 search with no count and no find gives, as Nightscout gives
const TreatmentsDefaultCount = 100
