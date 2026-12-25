package config

import (
	"bufio"
	"encoding/base32"
	"flag"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"nighttroop.t1d.nz/data/events"
	"nighttroop.t1d.nz/data/retention"
	"nighttroop.t1d.nz/utils"
	"nighttroop.t1d.nz/utils/authclients"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/geoip"
	"nighttroop.t1d.nz/utils/security"
	"nighttroop.t1d.nz/utils/usage"
)

// DefaultSupportEmail and DefaultOperatorName are the support email address and operator when SUPPORT_EMAIL and
// OPERATOR_NAME are not set, in development and test only: production and staging must name their own
const (
	DefaultSupportEmail = "nighttroop@t1d.nz"
	DefaultOperatorName = "T1DNZ"
)

// Why a server turned S3 off at start, as ServerStatus.S3Off
const (
	// S3OffConflict is a control DB that is set up and is not the one replicated in S3
	S3OffConflict = "conflict"
	// S3OffCheck is a control DB that could not be checked against the replica in S3
	S3OffCheck = "check"
	// S3OffReplication is a control DB whose replication could not start
	S3OffReplication = "replication"
)

// ServerStatus records which optional services are working. It is filled in
// at startup and read by anything that depends on them.
type ServerStatus struct {
	S3Working bool
	// S3Down is whether S3_URL is set and S3 was not working at start, so the server started without it
	S3Down bool
	// S3Off is why the server turned S3 off at start although S3 works, for the control site's banner: the control DB
	// is not its replica's, could not be checked against it, or could not be replicated. Empty when it did not.
	S3Off         string
	SentryWorking bool
	// PagerDutyWorking is whether PAGERDUTY_ROUTING_KEY is set, so the admin is paged
	PagerDutyWorking bool
	// HighResources are the server's resources at or over their alert levels at its last check
	HighResources []ResourceLevel
	// Sites is how many sites the server has, and MaxSites how many MAX_SITES lets the public create
	Sites    int
	MaxSites int
	// UnavailableSites are the sites whose DB is not open, as it was missing or did not open at start, by site ID with
	// why
	UnavailableSites map[string]string
}

// SitesNearLimit is whether the server has 90% or more of the sites MAX_SITES allows
func (s ServerStatus) SitesNearLimit() bool {
	return s.MaxSites > 0 && s.Sites*10 >= s.MaxSites*9
}

// SitesAtLimit is whether the server has as many sites as MAX_SITES allows, or more
func (s ServerStatus) SitesAtLimit() bool {
	return s.MaxSites > 0 && s.Sites >= s.MaxSites
}

// ResourceLevel is one of the server's resources at a check: memory or disk, its percent used of its total bytes, or
// cpu, the seconds it was at 100%, and its alert level
type ResourceLevel struct {
	Resource string   `json:"resource"`
	Value    float64  `json:"value"`
	Limit    float64  `json:"limit"`
	Total    *float64 `json:"total,omitempty"`
}

type ServerConfig struct {
	Mode consts.ServerMode

	Status ServerStatus

	HostName     string
	HostPort     int
	HostProtocol string // http or https, used for generating links.
	// MetricsPort is the port the metrics are served on, in Prometheus's format; 0 serves none
	MetricsPort int
	// MaxRequestBodyBytes is the largest request body read, so a huge upload cannot exhaust memory while it is decoded
	MaxRequestBodyBytes int64
	// RequestsInFlightPerCPU and RequestsBacklogPerCPU are how many requests a CPU works on at once, and how many more
	// wait for one to finish, before the rest are refused as the server is busy
	RequestsInFlightPerCPU int
	RequestsBacklogPerCPU  int

	// Some common Host URLs cached here so we dont fmt.Sprintf them all the time
	HostURLWithPort string

	// File system
	DataDir string

	// s3 config
	S3Bucket          string
	S3URL             string
	S3AccessKeyID     string
	S3AccessSecretKey string

	// sentry
	SentryDSN string

	// PagerDutyRoutingKey is the integration key of the PagerDuty service that pages the admin, and
	// PagerDutyEventsURL where its events are sent; with no key the admin is not paged
	PagerDutyRoutingKey string
	PagerDutyEventsURL  string

	// ResendAPIKey is the API key of the Resend account emails are sent with, ResendFrom who they are from, an
	// address of a domain verified in it, and ResendAPIURL where they are sent. Without the key and the address no
	// email is sent, and a site cannot give one.
	ResendAPIKey string
	ResendFrom   string
	ResendAPIURL string

	// Deployment names this server among those running Nighttroop, e.g. one of several staging servers, as Sentry's
	// environment its errors are reported under
	Deployment string

	// SupportEmail is where users contact the server's operator, linked from every page's footer and in the terms
	// of service and privacy policy
	SupportEmail string

	// OperatorName is who runs this server, as named in the terms of service and privacy policy
	OperatorName string

	// FeedbackURL, when set, is where users give feedback, e.g. a Google Form or GitHub issues, linked from every
	// page's footer and the home page
	FeedbackURL string

	// TestSite shows every page a large banner saying it is a test site whose data is wiped, so it is not taken for
	// a real one: a staging server always is
	TestSite bool

	// CaptureRequests, in staging, keeps every request and its response, with their headers and bodies, as a log in
	// the logs DB, to see and download what clients such as Loop, AAPS and Trio send
	CaptureRequests bool

	// StagingAdminPassword and StagingAdminTOTPSecret, in staging, are the control admin made when it starts without
	// one, so wiping its data never needs it set up again. The TOTP secret is base32, as authenticator apps take it.
	StagingAdminPassword   string
	StagingAdminTOTPSecret string

	// GeoIPDBPath is a DB-IP IP to City Lite database, for the city sign ins are from; without one only the country is
	GeoIPDBPath string

	// AllowedCountries are the only countries, by ISO 3166-1 alpha-2 code, that can create sites, sign in and
	// recover; empty allows every country, and an address whose country is not known is allowed. To limit a server,
	// copy every country DB-IP knows, below, into ALLOWED_COUNTRIES and remove the ones it is not for:
	//   AD,AE,AF,AG,AI,AL,AM,AO,AQ,AR,AS,AT,AU,AW,AX,AZ,BA,BB,BD,BE,BF,BG,BH,BI,BJ,BL,BM,BN,BO,BQ,BR,BS,BT,BV,BW,BY,BZ,
	//   CA,CC,CD,CF,CG,CH,CI,CK,CL,CM,CN,CO,CR,CU,CV,CW,CX,CY,CZ,DE,DJ,DK,DM,DO,DZ,EC,EE,EG,EH,ER,ES,ET,FI,FJ,FK,FM,FO,
	//   FR,GA,GB,GD,GE,GF,GG,GH,GI,GL,GM,GN,GP,GQ,GR,GS,GT,GU,GW,GY,HK,HM,HN,HR,HT,HU,ID,IE,IL,IM,IN,IO,IQ,IR,IS,IT,JE,
	//   JM,JO,JP,KE,KG,KH,KI,KM,KN,KP,KR,KW,KY,KZ,LA,LB,LC,LI,LK,LR,LS,LT,LU,LV,LY,MA,MC,MD,ME,MF,MG,MH,MK,ML,MM,MN,MO,
	//   MP,MQ,MR,MS,MT,MU,MV,MW,MX,MY,MZ,NA,NC,NE,NF,NG,NI,NL,NO,NP,NR,NU,NZ,OM,PA,PE,PF,PG,PH,PK,PL,PM,PN,PR,PS,PT,PW,
	//   PY,QA,RE,RO,RS,RU,RW,SA,SB,SC,SD,SE,SG,SH,SI,SJ,SK,SL,SM,SN,SO,SR,SS,ST,SV,SX,SY,SZ,TC,TD,TF,TG,TH,TJ,TK,TL,TM,
	//   TN,TO,TR,TT,TV,TW,TZ,UA,UG,UM,US,UY,UZ,VA,VC,VE,VG,VI,VN,VU,WF,WS,XK,YE,YT,ZA,ZM,ZW
	AllowedCountries []string

	// Unauthenticated Rate Limits
	GlobalRateLimit int
	GlobalRateBurst int

	GlobalIPPerMinuteLimit int
	GlobalIPPerMinuteBurst int

	SiteLoginPerMinuteLimit int
	SiteLoginPerMinuteBurst int
	// SiteLoginNamePerMinute is a login name's limit across every IP, to cap guessing spread over many
	SiteLoginNamePerMinuteLimit int
	SiteLoginNamePerMinuteBurst int

	SiteUnauthPerMinuteLimit int
	SiteUnauthPerMinuteBurst int

	// Authenticated Rate Limits
	SiteGETPerMinuteLimit              int
	SiteGETPerMinuteBurst              int
	SitePOSTPerMinuteLimit             int
	SitePOSTPerMinuteBurst             int
	SitePOSTFlaggedPerMinuteLimit      int
	SitePOSTFlaggedPerMinuteBurst      int
	SiteUpdateConnectorsPerMinuteLimit int
	SiteUpdateConnectorsPerMinuteBurst int

	// Each identity create hashes a password with bcrypt
	SiteIdentityCreatePerMinuteLimit int
	SiteIdentityCreatePerMinuteBurst int

	// Each download of a site's data copies its whole DB
	SiteDownloadPerMinuteLimit int
	SiteDownloadPerMinuteBurst int
	// Each printable report builds four months of the site's reports
	SiteReportPrintPerMinuteLimit int
	SiteReportPrintPerMinuteBurst int
	// SiteBackfillPerMinuteLimit and Burst are a site's connector backfills, all its connectors' together
	SiteBackfillPerMinuteLimit int
	SiteBackfillPerMinuteBurst int
	// SitePushPerMinuteLimit and Burst cap the pushes a site sends, each a request to Apple or Firebase
	SitePushPerMinuteLimit int
	SitePushPerMinuteBurst int
	// SiteEmailPerMinuteLimit and Burst cap the emails every site together sends, as each site's one an hour, of any
	// number of sites, would otherwise use up the server's email account
	SiteEmailPerMinuteLimit int
	SiteEmailPerMinuteBurst int
	// ConnectorSyncPerMinuteLimit and Burst cap the syncs from a Nightscout host, or of a Dexcom or LibreLinkUp
	// connector, so a host many sites sync from, or a fault in scheduling, is never synced too often
	ConnectorSyncPerMinuteLimit int
	ConnectorSyncPerMinuteBurst int

	//
	// Site Create Rate Limits
	SiteCreateGlobalPerMinuteLimit int
	SiteCreateGlobalPerMinuteBurst int
	SiteCreateIPPerMinuteLimit     float64
	SiteCreateIPPerMinuteBurst     int

	// RetentionHotDays is how many days of a site are kept as rows, RETENTION_HOT_DAYS, and RetentionDeleteRows whether
	// the rows of older days are deleted once their cold day has them, RETENTION_DELETE_ROWS (see docs/retention.md)
	RetentionHotDays    int
	RetentionDeleteRows bool

	//
	// Site Limits
	MaxSites             int
	MaxIdentitiesPerSite int

	DeleteAfterInactivityMins int
	// DisableAfterInactivityDays is how long a site goes unwritten or unseen before the control plane marks it inactive
	DisableAfterInactivityDays int

	// MemoryAlertPercent and DiskAlertPercent are the memory and DB disk used, and CPUPeggedAlertSeconds how long the
	// CPU is at 100%, at or over which a check of the server's resources warns the control site; disk only warns while
	// under DiskAlertFreeGB is free
	MemoryAlertPercent    int
	DiskAlertPercent      int
	DiskAlertFreeGB       int
	CPUPeggedAlertSeconds int
	// DiskRefuseFreeMB is the free MB on the DBs' disk under which sites are not created and site writes that add data
	// are refused, as a full disk stops every site
	DiskRefuseFreeMB int

	// Backup Config
	// SiteBackupIntervalInSeconds is how old a written site's backup is before it is backed up again
	SiteBackupIntervalInSeconds int
	// SiteBackupRetentionDays is how long S3 keeps a site backup or archive after a newer upload replaces it
	SiteBackupRetentionDays int
	// ControlBackupRetentionDays is how long S3 keeps a control backup after a newer upload replaces it
	ControlBackupRetentionDays int

	// Connector Config: the syncs the workflow runner sends at one time, and how often the Nightscout connectors whose
	// next entry is due are synced
	BackgroundConnectorWorkers int
	ConnectorIntervalInSeconds int
	// BackfillDays is how far back before a site's oldest glucose reading a backfill fetches records
	BackfillDays int

	// LogsDBMaxRowsPerTable is how many of the newest logs, events and errors are kept in each of their tables
	LogsDBMaxRowsPerTable int
	// LogsDBMaxDays is how many days a log, event or error is kept
	LogsDBMaxDays int

	// SlowQueryMS is how many milliseconds a DB query runs before it is logged as slow, with its name; 0 logs none
	SlowQueryMS int
	// QuerySamplePercent is how many in a hundred DB queries are kept in the usage page's slowest queries
	QuerySamplePercent int

	// Socket.IO Config, what one site's live update sessions may hold and send
	SocketPingIntervalInSeconds int
	SocketPingTimeoutInSeconds  int
	SocketMaxPayloadBytes       int
	SocketMaxSessionsPerSite    int
	SocketMaxUnauthPerIP        int // of a site's sessions, how many one IP may hold before they are given access
	SocketMaxBufferedPackets    int
	SocketMaxBufferedBytes      int
	SocketMaxPacketsPerSecond   float64

	RateLimiters *RateLimiters
	// RecentClients is where each identity recently authenticated from, for its site's admin to see
	RecentClients *authclients.Recent
	// GeoIP estimates where a client's IP address is, as recorded on its sign ins
	GeoIP *geoip.Locator

	// Events is every event on the server, by site ID: each change to a site's models, for live updates and alarms,
	// and each one done to a site or the server, which the logs DB also keeps
	Events *events.SiteBus

	// Usage counts how the server is used since it started, for control's usage page
	Usage *usage.Tracker

	// These keys are used to encrypt secrets in the DB and S3 at rest
	// This has the option to add additional keys
	Security   *security.SecurityConfig
	RawKeySets string
	// RawNamedKeySets is the value of each KEY_SET_<NAME>, by its name: a generation of keys added to roll the keys
	RawNamedKeySets map[string]string
	// keyGenerations are the keys read from both, KEY_SETS' first. Test mode has its own keys, and none here.
	keyGenerations []*security.Generation

	// TrustedProxies are the reverse proxies, such as Fly's in front of the server, whose X-Forwarded-For is believed
	TrustedProxies []netip.Prefix
	// NighttroopDomains are the domains of each Nighttroop server of this operator, this one and the others, in lower
	// case. A site does not sync from a Nightscout URL under one, or two sites would copy each record in a circle.
	NighttroopDomains []string
}

const SITE_GET_LIMIT = 180

// SITE_POST_LIMIT is an identity's writes a minute; its burst is 12 times it, a day's AAPS backlog of about 650
// readings, device statuses and treatments uploaded at once
const SITE_POST_LIMIT = 60

// SITE_POST_FLAGGED_LIMIT is the writes a minute of a site flagged for abuse, 1/20 of a site's; its burst is 3 times it
const SITE_POST_FLAGGED_LIMIT = SITE_POST_LIMIT * SiteIdentitiesShare / 20

// Priority is
// 1. Args
// 2. ENVAR
// 4. .env
// 5. Default
func NewServerConfig() (*ServerConfig, error) {
	mode, dotenv, err := readFlagsAndDotEnv()
	if err != nil {
		return nil, err
	}

	setupLogging(mode)

	serverConfig, err := readServerConfig(mode, dotenv)
	if err != nil {
		return nil, err
	}

	if err := rejectUnknownVariables(dotenv); err != nil {
		return nil, err
	}
	if err := serverConfig.ValidateClean(); err != nil {
		return nil, err
	}

	// Before the keys are made from it, which panics
	if serverConfig.Mode != consts.Test {
		if serverConfig.keyGenerations, err = security.ReadGenerations(serverConfig.RawKeySets, serverConfig.RawNamedKeySets); err != nil {
			return nil, err
		}
	}

	serverConfig.setHostURLs()
	serverConfig.startServices()

	printServerConfig(serverConfig)
	return &serverConfig, nil
}

// readFlagsAndDotEnv are the server's mode and the variables from its flags over its mode's .env file
func readFlagsAndDotEnv() (consts.ServerMode, map[string]string, error) {
	flagsnev := compileFlags()

	mode, err := findMode(flagsnev, testing.Testing())
	if err != nil {
		return "", nil, err
	}
	dotenv, err := compileDotEnvFile(mode)
	if err != nil {
		return mode, nil, err
	}

	dotenv = MergeMaps(dotenv, flagsnev) // flags override .env
	// MODE has already been read by findMode, so it is not left over as an unknown variable
	delete(dotenv, "MODE")
	return mode, dotenv, nil
}

// readServerConfig reads each setting from the environment, then dotenv, then its default, removing what it reads
// from dotenv, so the variables left in it are unknown
func readServerConfig(mode consts.ServerMode, dotenv map[string]string) (ServerConfig, error) {
	// Only development and test default to the project's own operator, so no other server names it as theirs
	supportEmail, operatorName := "", ""
	if mode == consts.Development || mode == consts.Test {
		supportEmail, operatorName = DefaultSupportEmail, DefaultOperatorName
	}
	// DEFAULTS
	serverConfig := ServerConfig{
		Mode: mode,

		// Host config
		HostName:     configStringSelect(dotenv, "HOST_NAME", "nt.local.t1d.nz"),
		HostPort:     configIntSelect(dotenv, "HOST_PORT", 3000),
		HostProtocol: configStringSelect(dotenv, "HOST_PROTOCOL", "https"),
		MetricsPort:  configIntSelect(dotenv, "METRICS_PORT", 0),
		// Far above an uploader's batch of 100 records
		MaxRequestBodyBytes: int64(configIntSelect(dotenv, "MAX_REQUEST_BODY_BYTES", 4000000)),
		// A request takes a CPU tens of milliseconds, so this many at once is a second or so of work queued
		RequestsInFlightPerCPU: configIntSelect(dotenv, "REQUESTS_IN_FLIGHT_PER_CPU", 16),
		RequestsBacklogPerCPU:  configIntSelect(dotenv, "REQUESTS_BACKLOG_PER_CPU", 64),

		// Filesystem
		DataDir: configStringSelect(dotenv, "DATA_DIR", "./.dbs"),

		// s3 config
		S3Bucket:          configStringSelect(dotenv, "S3_BUCKET", "mybucket"),
		S3URL:             configStringSelect(dotenv, "S3_URL", ""),
		S3AccessKeyID:     configStringSelect(dotenv, "S3_ACCESS_KEY", "minioadmin"),
		S3AccessSecretKey: configStringSelect(dotenv, "S3_SECRET_KEY", "minioadmin"),

		// sentry
		SentryDSN: configStringSelect(dotenv, "SENTRY_DSN", ""),
		// pagerduty
		PagerDutyRoutingKey: configStringSelect(dotenv, "PAGERDUTY_ROUTING_KEY", ""),
		PagerDutyEventsURL:  configStringSelect(dotenv, "PAGERDUTY_EVENTS_URL", "https://events.pagerduty.com/v2/enqueue"),

		// email
		ResendAPIKey: configStringSelect(dotenv, "RESEND_API_KEY", ""),
		ResendFrom:   configStringSelect(dotenv, "RESEND_FROM", ""),
		ResendAPIURL: configStringSelect(dotenv, "RESEND_API_URL", "https://api.resend.com/emails"),
		Deployment:   configStringSelect(dotenv, "DEPLOYMENT", "development"),

		SupportEmail: configStringSelect(dotenv, "SUPPORT_EMAIL", supportEmail),
		OperatorName: configStringSelect(dotenv, "OPERATOR_NAME", operatorName),
		FeedbackURL:  configStringSelect(dotenv, "FEEDBACK_URL", ""),
		TestSite:     mode == consts.Staging,
		// Read in every mode, but only on in staging, as it keeps sites' data in the logs
		CaptureRequests: configStringSelect(dotenv, "CAPTURE_REQUESTS", "") == "true" && mode == consts.Staging,

		StagingAdminPassword:   configStringSelect(dotenv, "STAGING_ADMIN_PASSWORD", ""),
		StagingAdminTOTPSecret: configStringSelect(dotenv, "STAGING_ADMIN_TOTP_SECRET", ""),
		GeoIPDBPath:            configStringSelect(dotenv, "GEOIP_DB_PATH", ""),

		// security
		RawKeySets:      configStringSelect(dotenv, consts.KEY_SETS_ENV_KEY, ""),
		RawNamedKeySets: NamedKeySets(dotenv),

		// RATE LIMITERS, from estimates of real use rather than measured traffic

		// Public RateLimits
		// Stop DDOS doing downloads: twice what 10,000 sites make, each with AAPS, AAPSClient and 10 followers polling a minute
		GlobalRateLimit:        configIntSelect(dotenv, "GLOBAL_RATE_LIMIT", 1200000),
		GlobalRateBurst:        configIntSelect(dotenv, "GLOBAL_RATE_BURST", 1200000),
		GlobalIPPerMinuteLimit: configIntSelect(dotenv, "GLOBAL_IP_PER_MINUTE_LIMIT", SITE_GET_LIMIT*4), // Single IP can fully manage 4 sites
		GlobalIPPerMinuteBurst: configIntSelect(dotenv, "GLOBAL_IP_PER_MINUTE_BURST", SITE_GET_LIMIT*8),

		SiteLoginPerMinuteLimit: configIntSelect(dotenv, "SITE_LOGIN_PER_MINUTE_LIMIT", 1), // Stop credential stuffing
		SiteLoginPerMinuteBurst: configIntSelect(dotenv, "SITE_LOGIN_PER_MINUTE_BURST", 10),
		// A name's logins from every IP, far above one IP's, so one IP cannot lock others out of it
		SiteLoginNamePerMinuteLimit: configIntSelect(dotenv, "SITE_LOGIN_NAME_PER_MINUTE_LIMIT", 30),
		SiteLoginNamePerMinuteBurst: configIntSelect(dotenv, "SITE_LOGIN_NAME_PER_MINUTE_BURST", 60),

		SiteUnauthPerMinuteLimit: configIntSelect(dotenv, "SITE_UNAUTH_PER_MINUTE_LIMIT", 60), // What one IP may send a site before it authenticates, so bad tokens cannot spend the site's limit
		SiteUnauthPerMinuteBurst: configIntSelect(dotenv, "SITE_UNAUTH_PER_MINUTE_BURST", 360),

		// Site Create Rate Limits
		SiteCreateGlobalPerMinuteLimit: configIntSelect(dotenv, "SITE_CREATE_GLOBAL_PER_MINUTE_LIMIT", 7), // If maxed out this filles up in a day
		SiteCreateGlobalPerMinuteBurst: configIntSelect(dotenv, "SITE_CREATE_GLOBAL_PER_MINUTE_BURST", 20),
		SiteCreateIPPerMinuteLimit:     configFloatSelect(dotenv, "SITE_CREATE_IP_PER_MINUTE_LIMIT", 0.1), // 1 event every 10 minutes
		SiteCreateIPPerMinuteBurst:     configIntSelect(dotenv, "SITE_CREATE_IP_PER_MINUTE_BURST", 1),

		// Authed
		// Site Rate Limits
		SiteGETPerMinuteLimit:              configIntSelect(dotenv, "SITE_GET_PER_MINUTE_LIMIT", SITE_GET_LIMIT),
		SiteGETPerMinuteBurst:              configIntSelect(dotenv, "SITE_GET_PER_MINUTE_BURST", SITE_GET_LIMIT*2),
		SitePOSTPerMinuteLimit:             configIntSelect(dotenv, "SITE_POST_PER_MINUTE_LIMIT", SITE_POST_LIMIT),
		SitePOSTPerMinuteBurst:             configIntSelect(dotenv, "SITE_POST_PER_MINUTE_BURST", SITE_POST_LIMIT*12),
		SitePOSTFlaggedPerMinuteLimit:      configIntSelect(dotenv, "SITE_POST_FLAGGED_PER_MINUTE_LIMIT", SITE_POST_FLAGGED_LIMIT),
		SitePOSTFlaggedPerMinuteBurst:      configIntSelect(dotenv, "SITE_POST_FLAGGED_PER_MINUTE_BURST", SITE_POST_FLAGGED_LIMIT*3),
		SiteUpdateConnectorsPerMinuteLimit: configIntSelect(dotenv, "SITE_UPDATE_CONNECTORS_PER_MINUTE_LIMIT", 1), // Stop sites from updating connector settings too much
		SiteUpdateConnectorsPerMinuteBurst: configIntSelect(dotenv, "SITE_UPDATE_CONNECTORS_PER_MINUTE_BURST", 4),

		SiteIdentityCreatePerMinuteLimit: configIntSelect(dotenv, "SITE_IDENTITY_CREATE_PER_MINUTE_LIMIT", 1), // Stop creating and deleting identities using up the CPU with bcrypt
		SiteIdentityCreatePerMinuteBurst: configIntSelect(dotenv, "SITE_IDENTITY_CREATE_PER_MINUTE_BURST", 5),

		SiteDownloadPerMinuteLimit:    configIntSelect(dotenv, "SITE_DOWNLOAD_PER_MINUTE_LIMIT", 1),
		SiteDownloadPerMinuteBurst:    configIntSelect(dotenv, "SITE_DOWNLOAD_PER_MINUTE_BURST", 3),
		SiteReportPrintPerMinuteLimit: configIntSelect(dotenv, "SITE_REPORT_PRINT_PER_MINUTE_LIMIT", 5),
		SiteReportPrintPerMinuteBurst: configIntSelect(dotenv, "SITE_REPORT_PRINT_PER_MINUTE_BURST", 10),
		SiteBackfillPerMinuteLimit:    configIntSelect(dotenv, "SITE_BACKFILL_PER_MINUTE_LIMIT", 1),
		SiteBackfillPerMinuteBurst:    configIntSelect(dotenv, "SITE_BACKFILL_PER_MINUTE_BURST", 2),
		SitePushPerMinuteLimit:        configIntSelect(dotenv, "SITE_PUSH_PER_MINUTE_LIMIT", 10),
		SitePushPerMinuteBurst:        configIntSelect(dotenv, "SITE_PUSH_PER_MINUTE_BURST", 30),
		SiteEmailPerMinuteLimit:       configIntSelect(dotenv, "SITE_EMAIL_PER_MINUTE_LIMIT", 1),
		SiteEmailPerMinuteBurst:       configIntSelect(dotenv, "SITE_EMAIL_PER_MINUTE_BURST", 10),
		ConnectorSyncPerMinuteLimit:   configIntSelect(dotenv, "CONNECTOR_SYNC_PER_MINUTE_LIMIT", 6),
		ConnectorSyncPerMinuteBurst:   configIntSelect(dotenv, "CONNECTOR_SYNC_PER_MINUTE_BURST", 1),

		//
		// Site Limits
		MaxSites:             configIntSelect(dotenv, "MAX_SITES", 10000),
		MaxIdentitiesPerSite: configIntSelect(dotenv, "MAX_IDENTITIES_PER_USER", 100),

		RetentionHotDays:    max(configIntSelect(dotenv, "RETENTION_HOT_DAYS", retention.DefaultHotDays), retention.MinHotDays),
		RetentionDeleteRows: configStringSelect(dotenv, "RETENTION_DELETE_ROWS", "true") != "false",

		LogsDBMaxRowsPerTable: configIntSelect(dotenv, "LOGS_DB_MAX_ROWS_PER_TABLE", 100000),
		LogsDBMaxDays:         configIntSelect(dotenv, "LOGS_DB_MAX_DAYS", 90),
		SlowQueryMS:           configIntSelect(dotenv, "SLOW_QUERY_MS", 100),
		QuerySamplePercent:    configIntSelect(dotenv, "QUERY_SAMPLE_PERCENT", 10),

		// Archiving limits
		DeleteAfterInactivityMins:  configIntSelect(dotenv, "DELETE_AFTER_INACTIVITY_MINS", 60*24*7), // 1 week
		DisableAfterInactivityDays: configIntSelect(dotenv, "DISABLE_AFTER_INACTIVITY_DAYS", 7),

		// Resource alerts
		MemoryAlertPercent:    configIntSelect(dotenv, "MEMORY_ALERT_PERCENT", 60),
		DiskAlertPercent:      configIntSelect(dotenv, "DISK_ALERT_PERCENT", 60),
		DiskAlertFreeGB:       configIntSelect(dotenv, "DISK_ALERT_FREE_GB", 100),
		DiskRefuseFreeMB:      configIntSelect(dotenv, "DISK_REFUSE_FREE_MB", 256),
		CPUPeggedAlertSeconds: configIntSelect(dotenv, "CPU_PEGGED_ALERT_SECONDS", 20),

		// Backup Config
		SiteBackupIntervalInSeconds: configIntSelect(dotenv, "SITE_BACKUP_INTERVAL_IN_SECONDS", 3600), // 1 hour
		SiteBackupRetentionDays:     configIntSelect(dotenv, "SITE_BACKUP_RETENTION_DAYS", 30),
		ControlBackupRetentionDays:  configIntSelect(dotenv, "CONTROL_BACKUP_RETENTION_DAYS", 90),

		// Connector Config
		BackgroundConnectorWorkers: configIntSelect(dotenv, "BACKGROUND_CONNECTOR_WORKERS", 5),
		ConnectorIntervalInSeconds: configIntSelect(dotenv, "CONNECTOR_INTERVAL_IN_SECONDS", 5),
		BackfillDays:               configIntSelect(dotenv, "BACKFILL_DAYS", 7),

		// Socket.IO Config
		SocketPingIntervalInSeconds: configIntSelect(dotenv, "SOCKET_PING_INTERVAL_IN_SECONDS", 25), // Nightscout's, which v2 clients expect
		SocketPingTimeoutInSeconds:  configIntSelect(dotenv, "SOCKET_PING_TIMEOUT_IN_SECONDS", 20),
		SocketMaxPayloadBytes:       configIntSelect(dotenv, "SOCKET_MAX_PAYLOAD_BYTES", 100000),  // The largest POST body or websocket message
		SocketMaxSessionsPerSite:    configIntSelect(dotenv, "SOCKET_MAX_SESSIONS_PER_SITE", 300), // Stop one site holding every connection
		SocketMaxBufferedPackets:    configIntSelect(dotenv, "SOCKET_MAX_BUFFERED_PACKETS", 1000), // A client too slow to collect its packets is closed
		SocketMaxBufferedBytes:      configIntSelect(dotenv, "SOCKET_MAX_BUFFERED_BYTES", 2000000),
		SocketMaxPacketsPerSecond:   configFloatSelect(dotenv, "SOCKET_MAX_PACKETS_PER_SECOND", 20), // A client sending faster, past a burst of 5 seconds' worth, is closed
		// Stop one IP holding all of a site's sessions before they are given access, keeping its followers out
		// A household's apps, AAPS's and its followers' namespaces, reconnecting at once after a deploy
		SocketMaxUnauthPerIP: configIntSelect(dotenv, "SOCKET_MAX_UNAUTH_SESSIONS_PER_IP", 30),
	}

	serverConfig.NighttroopDomains = ParseDomains(configStringSelect(dotenv, "NIGHTTROOP_DOMAINS", "ntr.nz,nighttroop.nz"))
	var err error
	serverConfig.TrustedProxies, err = ParseTrustedProxies(configStringSelect(dotenv, "TRUSTED_PROXIES", "127.0.0.1,::1"))
	if err != nil {
		return serverConfig, err
	}
	// A list that does not read fails the server, rather than letting every country in
	serverConfig.AllowedCountries, err = parseCountries(configStringSelect(dotenv, "ALLOWED_COUNTRIES", ""))
	return serverConfig, err
}

// rejectUnknownVariables fails if any variable is left in dotenv after the config is read, e.g. a misspelt one
func rejectUnknownVariables(dotenv map[string]string) error {
	if len(dotenv) > 0 {
		slog.Error("Unknown .env variables: ", "variables", func() []string {
			var keys []string
			for k := range dotenv {
				keys = append(keys, k)
			}
			return keys
		}())
		return fmt.Errorf("unknown .env variables")
	}
	return nil
}

// setHostURLs precomputes the host's URLs from its protocol, name and port
func (config *ServerConfig) setHostURLs() {
	config.HostURLWithPort = config.LinkURL("")
}

// startServices builds what the server shares across requests from the config, e.g. its rate limiters and keys
func (config *ServerConfig) startServices() {
	config.RateLimiters = NewRateLimiters(*config)
	config.RecentClients = authclients.New(10_000)
	config.GeoIP = geoip.New(config.GeoIPDBPath)
	config.Events = events.NewSiteBus()
	config.Usage = usage.New()

	config.Security = security.NewSecurityConfig(config.RawKeySets, config.Mode, config.HostName, config.IsHTTPS())
	if len(config.keyGenerations) > 1 {
		// KEY_SETS is the primary until the control DB is open, and says which is (db.LoadKeySets)
		if err := config.Security.UseKeySets(config.keyGenerations, security.KeySets{}); err != nil {
			panic(fmt.Sprintf("Failed to create encryption keys: %v", err))
		}
	}
}

func (config *ServerConfig) IsDev() bool {
	return config.Mode == consts.Development
}

func (config *ServerConfig) IsProd() bool {
	return config.Mode == consts.Production
}

func (config *ServerConfig) IsTest() bool {
	return config.Mode == consts.Test
}

func (config *ServerConfig) IsStaging() bool {
	return config.Mode == consts.Staging
}

// VirtualConnectorAllowed is whether sites can sync the virtual source's made-up glucose: on a development, test or staging
// server, never in production, where it could be taken for real data
func (config *ServerConfig) VirtualConnectorAllowed() bool {
	return config.IsDevOrTest() || config.IsStaging()
}

func (config *ServerConfig) IsDevOrTest() bool {
	return config.IsDev() || config.IsTest()
}

func (config *ServerConfig) DBDir() string {
	return fmt.Sprintf("%s/db", config.DataDir)
}

func (config *ServerConfig) BackupDir() string {
	return fmt.Sprintf("%s/backup", config.DataDir)
}

func (config *ServerConfig) GetBcryptCost() int {
	if config.IsDevOrTest() {
		return bcrypt.MinCost
	}
	return bcrypt.DefaultCost
}

func (config *ServerConfig) ValidateClean() error {
	config.HostProtocol = strings.ToLower(config.HostProtocol)
	if config.HostProtocol != "http" && config.HostProtocol != "https" {
		return fmt.Errorf("invalid host protocol: %s", config.HostProtocol)
	}

	// Development has known passwords and TOTP, so it only runs locally, over http
	if config.HostProtocol == "https" && config.IsDev() {
		return fmt.Errorf("development mode is only for local use: set HOST_PROTOCOL=http, or MODE=production")
	}

	if config.HostProtocol == "http" && !config.IsDev() && !config.IsTest() {
		return fmt.Errorf("http is only allowed in development or test mode")
	}

	if strings.TrimSpace(config.OperatorName) == "" || strings.TrimSpace(config.SupportEmail) == "" {
		return fmt.Errorf("OPERATOR_NAME and SUPPORT_EMAIL must be set: who runs this server, and how its users contact them")
	}

	// 0 minutes deletes each new site at once, and 0 days keeps no old version of a backup
	for _, setting := range []struct {
		name  string
		value int
	}{
		{"DELETE_AFTER_INACTIVITY_MINS", config.DeleteAfterInactivityMins},
		{"SITE_BACKUP_INTERVAL_IN_SECONDS", config.SiteBackupIntervalInSeconds},
		{"SITE_BACKUP_RETENTION_DAYS", config.SiteBackupRetentionDays},
		{"CONTROL_BACKUP_RETENTION_DAYS", config.ControlBackupRetentionDays},
	} {
		if setting.value < 1 {
			return fmt.Errorf("%s must be at least 1, not %d", setting.name, setting.value)
		}
	}

	if !config.IsDevOrTest() {
		if err := validateSecrets(config.RawKeySets, config.RawNamedKeySets, config.S3URL, config.S3AccessKeyID, config.S3AccessSecretKey); err != nil {
			return err
		}
		if config.S3URL != "" && config.S3Bucket == "" {
			return fmt.Errorf("S3_URL is set, so S3_BUCKET must be set")
		}
	}

	// A production server restores its control DB from its replica in S3, so one that lost its data never starts new
	if config.IsProd() && config.S3URL == "" {
		return fmt.Errorf("production needs S3_URL: the control DB is replicated to S3, and restored from it when it is missing")
	}

	if config.IsStaging() {
		return validateStagingAdmin(config.StagingAdminPassword, config.StagingAdminTOTPSecret)
	}

	return nil
}

// validateSecrets refuses the public keys and S3 credentials of .env.dev, .env.test and the docker-compose MinIO, which
// anyone could use to sign control logins, and read secrets and backups, on a server outside development and test
func validateSecrets(keySets string, namedKeySets map[string]string, s3URL, s3AccessKey, s3SecretKey string) error {
	if security.UsesDevKeySets(keySets, namedKeySets) {
		return fmt.Errorf("KEY_SETS or a KEY_SET_<NAME> has the public development and test keys: make new ones with cmd/keysets/create_keysets.go")
	}
	if s3URL == "" {
		return nil
	}
	// The control DB's replica is encrypted by S3 with its own key (SSE-C), which S3 takes only over HTTPS
	if !strings.HasPrefix(s3URL, "https://") {
		return fmt.Errorf("S3_URL must be HTTPS, so S3 encrypts the control DB's replica")
	}
	if s3AccessKey == "" || s3AccessKey == "minioadmin" {
		return fmt.Errorf("S3_URL is set, so S3_ACCESS_KEY must be set, and not to the development MinIO's minioadmin")
	}
	if s3SecretKey == "" || s3SecretKey == "minioadmin" {
		return fmt.Errorf("S3_URL is set, so S3_SECRET_KEY must be set, and not to the development MinIO's minioadmin")
	}
	return nil
}

// validateStagingAdmin refuses a staging admin whose password is short, or whose TOTP secret is not base32 of at
// least 16 characters (80 bits), the least authenticator apps take
func validateStagingAdmin(password, totpSecret string) error {
	if len(password) < 16 {
		return fmt.Errorf("staging needs STAGING_ADMIN_PASSWORD of at least 16 characters")
	}
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(strings.TrimRight(totpSecret, "=")))
	if err != nil || len(key) < 10 {
		return fmt.Errorf("staging needs STAGING_ADMIN_TOTP_SECRET of at least 16 base32 characters")
	}
	return nil
}

// parseCountries reads comma separated ISO 3166-1 alpha-2 country codes, e.g. "NZ,AU"
func parseCountries(raw string) ([]string, error) {
	countries := []string{}
	for _, part := range strings.Split(raw, ",") {
		code := strings.ToUpper(strings.TrimSpace(part))
		if code == "" {
			continue
		}
		if len(code) != 2 || code[0] < 'A' || code[0] > 'Z' || code[1] < 'A' || code[1] > 'Z' {
			return nil, fmt.Errorf("invalid country code in ALLOWED_COUNTRIES: %q", part)
		}
		countries = append(countries, code)
	}
	return countries, nil
}

// configSelect is envVar parsed from the environment, then dotenv, then the default. A value that does not parse
// keeps the default, as e.g. a 0 would turn a limit off. envVar is deleted from dotenv so we can find unknown keys later
func configSelect[T any](dotenv map[string]string, envVar string, defaultValue T, parse func(string) (T, error)) T {
	raw, ok := dotenv[envVar]
	delete(dotenv, envVar)
	if val, inEnv := os.LookupEnv(envVar); inEnv {
		raw, ok = val, true
	}
	if !ok {
		return defaultValue
	}

	value, err := parse(raw)
	if err != nil {
		slog.Error("Cannot parse config value, using the default", "envVar", envVar, "value", raw, "default", defaultValue, "error", err)
		return defaultValue
	}
	return value
}

// NamedKeySets is the value of each KEY_SET_<NAME> variable, by its name, from the environment, then dotenv, which
// they are removed from
func NamedKeySets(dotenv map[string]string) map[string]string {
	named := map[string]string{}
	for key, value := range dotenv {
		if name, ok := strings.CutPrefix(key, consts.KEY_SET_ENV_PREFIX); ok {
			named[name] = value
			delete(dotenv, key)
		}
	}
	for _, variable := range os.Environ() {
		key, value, _ := strings.Cut(variable, "=")
		if name, ok := strings.CutPrefix(key, consts.KEY_SET_ENV_PREFIX); ok {
			named[name] = value
		}
	}
	return named
}

func configStringSelect(dotenv map[string]string, envVar string, defaultValue string) string {
	return configSelect(dotenv, envVar, defaultValue, func(raw string) (string, error) { return raw, nil })
}

func configIntSelect(dotenv map[string]string, envVar string, defaultValue int) int {
	return configSelect(dotenv, envVar, defaultValue, strconv.Atoi)
}

func configFloatSelect(dotenv map[string]string, envVar string, defaultValue float64) float64 {
	return configSelect(dotenv, envVar, defaultValue, func(raw string) (float64, error) { return strconv.ParseFloat(raw, 64) })
}

// findMode is the MODE flag, else the MODE environment variable, else test under go test. Any other MODE is a startup
// error rather than a fallback, as development and test have known passwords, TOTP and keys: an unset or unknown
// MODE, or test outside go test
func findMode(flags map[string]string, underGoTest bool) (consts.ServerMode, error) {
	modeStr, ok := flags["MODE"]
	if !ok {
		modeStr, ok = os.LookupEnv("MODE")
	}
	if !ok {
		if underGoTest {
			return consts.Test, nil
		}
		return "", fmt.Errorf("MODE is not set: set MODE=production to serve, or pass -MODE=development to run locally")
	}

	mode, err := consts.ServerMode(modeStr).Normalize()
	if err != nil {
		return "", fmt.Errorf("invalid MODE: %w", err)
	}
	if mode == consts.Test && !underGoTest {
		return "", fmt.Errorf("MODE test is only for go test")
	}
	return mode, nil
}

func compileFlags() map[string]string {
	var mode string
	var hostName string
	var hostPort int
	var hostProtocol string

	flag.StringVar(&mode, "MODE", "", "development or production")
	flag.StringVar(&hostName, "HOST_NAME", "", "Host name for the server")
	flag.IntVar(&hostPort, "HOST_PORT", 0, "Host port for the server")
	flag.StringVar(&hostProtocol, "HOST_PROTOCOL", "", "Host protocol for the server (http or https)")

	flag.Parse()

	ret := map[string]string{}
	flag.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "MODE":
			ret["MODE"] = mode
		case "HOST_NAME":
			ret["HOST_NAME"] = hostName
		case "HOST_PORT":
			ret["HOST_PORT"] = fmt.Sprintf("%d", hostPort)
		case "HOST_PROTOCOL":
			ret["HOST_PROTOCOL"] = hostProtocol
		}
	})
	return ret
}

func compileDotEnvFile(mode consts.ServerMode) (map[string]string, error) {
	filename := ".env"
	switch mode {
	case consts.Development:
		filename = ".env.dev"
	case consts.Test:
		projectRoot := utils.FindProjectRoot()
		filename = filepath.Join(projectRoot, ".env.test")
	case consts.Production:
		filename = ".env"
	}

	return readDotEnvFile(filename)
}

func readDotEnvFile(filename string) (map[string]string, error) {
	envMap := make(map[string]string)

	file, err := os.Open(filename)
	if err != nil {
		slog.Warn(fmt.Sprintf("Could not open ENV file: %s", filename), "error", err)
		return envMap, nil
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue // Skip empty lines and comments
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue // Skip malformed lines
		}
		key := strings.TrimSpace(parts[0])
		value := strings.TrimSpace(parts[1])
		envMap[key] = value
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return envMap, nil
}

func printServerConfig(config ServerConfig) {
	// This is a concise printing of all non-secure information at startup
	slog.Info("Server Config",
		"Mode", map[consts.ServerMode]string{consts.Production: "Production", consts.Development: "Development", consts.Test: "Test", consts.Staging: "Staging"}[config.Mode],
		"Deployment", config.Deployment,
		"Operator", config.OperatorName,
		"CaptureRequests", config.CaptureRequests,
		"Host", fmt.Sprintf("%s://%s:%d", config.HostProtocol, config.HostName, config.HostPort),
		"S3", fmt.Sprintf("%s/%s", config.S3URL, config.S3Bucket),
		"TrustedProxies", config.TrustedProxies,
		"MaxRequestBodyBytes", config.MaxRequestBodyBytes,
		"RequestsInFlightPerCPU", config.RequestsInFlightPerCPU,
		"RequestsBacklogPerCPU", config.RequestsBacklogPerCPU,
		"GlobalRateLimit r/s", config.GlobalRateLimit,
		"GlobalRateBurst", config.GlobalRateBurst,
		"SiteGETPerMinuteLimit r/s", config.SiteGETPerMinuteLimit,
		"SiteGETPerMinuteBurst", config.SiteGETPerMinuteBurst,
		"SitePOSTPerMinuteLimit r/s", config.SitePOSTPerMinuteLimit,
		"SitePOSTPerMinuteBurst", config.SitePOSTPerMinuteBurst,
		"SitePOSTFlaggedPerMinuteLimit r/s", config.SitePOSTFlaggedPerMinuteLimit,
		"SitePOSTFlaggedPerMinuteBurst", config.SitePOSTFlaggedPerMinuteBurst,
		"SiteCreateGlobalPerMinuteLimit r/s", config.SiteCreateGlobalPerMinuteLimit,
		"SiteCreateGlobalPerMinuteBurst", config.SiteCreateGlobalPerMinuteBurst,
		"SiteCreateIPPerMinuteLimit r/s", config.SiteCreateIPPerMinuteLimit,
		"SiteCreateIPPerMinuteBurst", config.SiteCreateIPPerMinuteBurst,
		"MaxSites", config.MaxSites,
		"MaxIdentitiesPerSite", config.MaxIdentitiesPerSite,
		"DeleteAfterInactivityMins", config.DeleteAfterInactivityMins,
		"DisableAfterInactivityDays", config.DisableAfterInactivityDays,
		"LogsDBMaxRowsPerTable", config.LogsDBMaxRowsPerTable,
		"LogsDBMaxDays", config.LogsDBMaxDays,
		"SiteBackupIntervalInSeconds", config.SiteBackupIntervalInSeconds,
		"SiteBackupRetentionDays", config.SiteBackupRetentionDays,
		"ControlBackupRetentionDays", config.ControlBackupRetentionDays,
		"SocketMaxSessionsPerSite", config.SocketMaxSessionsPerSite,
		"SocketMaxUnauthPerIP", config.SocketMaxUnauthPerIP,
		"SocketMaxBufferedBytes", config.SocketMaxBufferedBytes,
		"SocketMaxPacketsPerSecond", config.SocketMaxPacketsPerSecond,
	)
}

func (config *ServerConfig) IsHTTPS() bool {
	// This should only be false in development
	return config.HostProtocol == "https"
}

// LinkURL is the address of the host, or of its subdomain when there is one, as links give it. Behind HTTPS it has no
// port, as the server only serves HTTP on HOST_PORT behind a proxy that takes HTTPS on 443; in development it is
// reached directly on HOST_PORT.
func (config *ServerConfig) LinkURL(subdomain string) string {
	host := config.HostName
	if subdomain != "" {
		host = subdomain + "." + host
	}
	if !config.IsHTTPS() {
		host = fmt.Sprintf("%s:%d", host, config.HostPort)
	}
	return config.HostProtocol + "://" + host
}

// RecoverURL is the public page a site's backup key gets a new admin login on
func (config *ServerConfig) RecoverURL() string {
	return config.LinkURL("") + "/recover"
}

// SiteURL is the address of the site with the subdomain
func (config *ServerConfig) SiteURL(subdomain string) string {
	return config.LinkURL(subdomain)
}

// SetupURL is the control site's page a new server is set up on
func (config *ServerConfig) SetupURL() string {
	return config.LinkURL("control") + "/setup"
}

// ParseDomains reads comma separated domains, e.g. "ntr.nz, Nighttroop.nz.", as lower case names with no dot at
// either end. An empty entry is left out, as it would be each host.
func ParseDomains(raw string) []string {
	domains := []string{}
	for _, part := range strings.Split(raw, ",") {
		if domain := strings.Trim(strings.ToLower(strings.TrimSpace(part)), "."); domain != "" {
			domains = append(domains, domain)
		}
	}
	return domains
}

// ParseTrustedProxies reads comma separated IPs or CIDR ranges, e.g. "127.0.0.1,::1,172.30.0.0/24"
func ParseTrustedProxies(raw string) ([]netip.Prefix, error) {
	prefixes := []netip.Prefix{}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if addr, err := netip.ParseAddr(part); err == nil {
			prefixes = append(prefixes, netip.PrefixFrom(addr, addr.BitLen()))
			continue
		}
		prefix, err := netip.ParsePrefix(part)
		if err != nil {
			return nil, fmt.Errorf("invalid TRUSTED_PROXIES entry %q: %w", part, err)
		}
		prefixes = append(prefixes, prefix.Masked())
	}
	return prefixes, nil
}

func MergeMaps(a, b map[string]string) map[string]string {
	result := make(map[string]string, len(a)+len(b))

	for k, v := range a {
		result[k] = v
	}

	for k, v := range b {
		result[k] = v // overrides existing keys
	}

	return result
}

// EmailWorking is whether emails can be sent: RESEND_API_KEY and RESEND_FROM are both set
func (c *ServerConfig) EmailWorking() bool {
	return c.ResendAPIKey != "" && c.ResendFrom != ""
}
