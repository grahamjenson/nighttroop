package config

import (
	"crypto/sha256"
	"encoding/hex"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"time"

	lru "github.com/hashicorp/golang-lru/v2"
	"golang.org/x/time/rate"
)

// This contains all rate limiters in the system
// This might be more efficient if joined together, but right now this is fine
type RateLimiters struct {
	// rates are each rate limit's rate, from the env unless a control admin set it
	rates *rateSettings

	userLoginRateLimiters *lru.Cache[string, *rate.Limiter]
	ipLoginRateLimiters   *lru.Cache[string, *rate.Limiter]

	siteUnauthRateLimiters *lru.Cache[string, *rate.Limiter]

	identityGETRateLimiters *lru.Cache[string, *rate.Limiter]
	siteGETRateLimiters     *lru.Cache[string, *rate.Limiter]

	identityPOSTRateLimiters *lru.Cache[string, *rate.Limiter]
	sitePOSTRateLimiters     *lru.Cache[string, *rate.Limiter]
	// siteFlaggedPOSTRateLimiters are the far lower write limits of sites flagged for abuse, spent as well as their own
	siteFlaggedPOSTRateLimiters *lru.Cache[string, *rate.Limiter]

	siteUpdateConnectorsRateLimiters *lru.Cache[string, *rate.Limiter]
	siteIdentityCreateRateLimiters   *lru.Cache[string, *rate.Limiter]
	siteDownloadRateLimiters         *lru.Cache[string, *rate.Limiter]
	siteReportPrintRateLimiters      *lru.Cache[string, *rate.Limiter]
	siteBackfillRateLimiters         *lru.Cache[string, *rate.Limiter]
	sitePushRateLimiters             *lru.Cache[string, *rate.Limiter]
	connectorSyncRateLimiters        *lru.Cache[string, *rate.Limiter]

	SiteCreateLimiter   *rate.Limiter
	siteCreateIpLimiter *lru.Cache[string, *rate.Limiter]
	// SiteEmailLimiter is the emails of every site together, as anyone can make many sites, and each sends one an hour
	SiteEmailLimiter *rate.Limiter

	GlobalRateLimiter    *rate.Limiter // Limiter for all requestes everywhere
	globalIPRateLimiters *lru.Cache[string, *rate.Limiter]
	// ControlRateLimiter is the control site's own limit at the global rate, for those not signed in to it, such as
	// its login, so a site using up the global limit cannot stop a control admin signing in to fix it
	ControlRateLimiter *rate.Limiter
}

// NewRateLimiters are the rate limiters at the config's rates, as the config makes, or a test of its own
func NewRateLimiters(config ServerConfig) *RateLimiters {
	maxSites := config.MaxSites
	// The caches keep an identity's, IP's or login's limiters for as many identities a site as a household uses, not
	// MAX_IDENTITIES_PER_USER, so a high one does not let unique IPs or names fill gigabytes; one pushed out starts full
	maxIdentities := min(config.MaxIdentitiesPerSite, cachedIdentitiesPerSite)
	wiggle := 2
	// We are using the hashicorp LRU to make sure that we dont run out of memory if all users with all identitys are hitting us always
	settings := rateDefaults(config)
	defaultRate := func(name string) Rate {
		return settings[slices.IndexFunc(settings, func(s RateSetting) bool { return s.Name == name })].Rate
	}
	return &RateLimiters{
		rates: &rateSettings{settings: settings},

		userLoginRateLimiters: lruMust(maxSites * maxIdentities * wiggle),
		ipLoginRateLimiters:   lruMust(maxSites * maxIdentities * wiggle * 2),

		siteUnauthRateLimiters: lruMust(maxSites * maxIdentities * wiggle * 2),

		identityGETRateLimiters: lruMust(maxSites * maxIdentities * wiggle),
		siteGETRateLimiters:     lruMust(maxSites * wiggle),

		identityPOSTRateLimiters: lruMust(maxSites * maxIdentities * wiggle),
		sitePOSTRateLimiters:     lruMust(maxSites * wiggle),

		siteFlaggedPOSTRateLimiters: lruMust(maxSites * wiggle),

		siteUpdateConnectorsRateLimiters: lruMust(maxSites * wiggle),
		siteIdentityCreateRateLimiters:   lruMust(maxSites * wiggle),
		siteDownloadRateLimiters:         lruMust(maxSites * wiggle),
		siteReportPrintRateLimiters:      lruMust(maxSites * wiggle),
		siteBackfillRateLimiters:         lruMust(maxSites * wiggle),
		sitePushRateLimiters:             lruMust(maxSites * wiggle),
		connectorSyncRateLimiters:        lruMust(maxSites * wiggle * 2),

		SiteCreateLimiter:   defaultRate("site_create").limiter(),
		siteCreateIpLimiter: lruMust(maxSites * wiggle),
		SiteEmailLimiter:    defaultRate("site_email").limiter(),

		GlobalRateLimiter:    defaultRate("global").limiter(),
		globalIPRateLimiters: lruMust(maxSites * maxIdentities * wiggle * 2), // If a DDOS attack wiped out this cache with unique addresses the global rate limiter would still catch it
		ControlRateLimiter:   defaultRate("global").limiter(),
	}

}

// cachedIdentitiesPerSite is how many identities a site's limiters are kept for: AAPS, AAPSClient, 10 followers, an
// admin and some to spare
const cachedIdentitiesPerSite = 20

func lruMust(maxEntries int) *lru.Cache[string, *rate.Limiter] {
	cache, err := lru.New[string, *rate.Limiter](maxEntries)
	if err != nil {
		panic(err)
	}

	return cache
}

func (r *RateLimiters) getOrCreateLimiter(limiters *lru.Cache[string, *rate.Limiter], key string, name string) *rate.Limiter {
	return r.getOrCreateScaledLimiter(limiters, key, name, 1)
}

// SiteIdentitiesShare is how many identities' worth of reads and writes a site's own limits allow, so one identity,
// such as a phone uploading a day's backlog, spends at most its own limit and leaves the site's other identities, a
// carer's app or AAPSClient, theirs
const SiteIdentitiesShare = 4

// getOrCreateScaledLimiter is the key's limiter, limited by scale times the named rate
func (r *RateLimiters) getOrCreateScaledLimiter(limiters *lru.Cache[string, *rate.Limiter], key string, name string, scale int) *rate.Limiter {
	// Keys come from user input (e.g. a login name), so hash them to keep every entry a fixed size
	sum := sha256.Sum256([]byte(key))
	key = hex.EncodeToString(sum[:])
	limiter, exists := limiters.Get(key)
	if !exists {
		// Many requests can first use a key at the same time: only the first adds its limiter, and the others use it, as
		// each limiter made and replaced would let its request spend a full burst
		made := r.rate(name).scaled(scale).limiter()
		if limiter, exists, _ = limiters.PeekOrAdd(key, made); !exists {
			limiter = made
		}
	}
	return limiter
}

// ipKey is what an IP's limiters are keyed on. An IPv6 address is keyed on its /64, as a host is usually given a whole
// /64 to pick addresses from, so stepping through it cannot reset its limits.
func ipKey(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	if addr = addr.Unmap(); addr.Is4() {
		return addr.String()
	}
	prefix, _ := addr.Prefix(64)
	return prefix.String()
}

// IPKey is ipKey for those that count IPs the way the rate limiters do, as the Socket.IO sessions each IP holds
func IPKey(ip string) string {
	return ipKey(ip)
}

func (r *RateLimiters) GetGlobalIPRateLimiter(ipAddress string) *rate.Limiter {
	return r.getOrCreateLimiter(r.globalIPRateLimiters, ipKey(ipAddress), "global_ip")
}

func (r *RateLimiters) GetSiteCreateIPRateLimiter(ipAddress string) *rate.Limiter {
	return r.getOrCreateLimiter(r.siteCreateIpLimiter, ipKey(ipAddress), "site_create_ip")
}

// //
// Site Rate Limiters
// //

func (r *RateLimiters) IdentityGETLimiter(identityID int64) *rate.Limiter {
	return r.getOrCreateLimiter(r.identityGETRateLimiters, strconv.FormatInt(identityID, 10), "site_get")
}

func (r *RateLimiters) IdentityPOSTLimiter(identityID int64) *rate.Limiter {

	return r.getOrCreateLimiter(r.identityPOSTRateLimiters, strconv.FormatInt(identityID, 10), "site_post")
}

func (r *RateLimiters) SiteGETLimiter(subdomain string) *rate.Limiter {
	return r.getOrCreateScaledLimiter(r.siteGETRateLimiters, subdomain, "site_get", SiteIdentitiesShare)
}

func (r *RateLimiters) SitePOSTLimiter(subdomain string) *rate.Limiter {
	return r.getOrCreateScaledLimiter(r.sitePOSTRateLimiters, subdomain, "site_post", SiteIdentitiesShare)
}

// SiteFlaggedPOSTLimiter is the writes of a site flagged for abuse, which spend it as well as the site's own limit
func (r *RateLimiters) SiteFlaggedPOSTLimiter(subdomain string) *rate.Limiter {
	return r.getOrCreateLimiter(r.siteFlaggedPOSTRateLimiters, subdomain, "site_post_flagged")
}

func (r *RateLimiters) SiteUpdateConnectorsLimiter(subdomain string) *rate.Limiter {
	return r.getOrCreateLimiter(r.siteUpdateConnectorsRateLimiters, subdomain, "site_update_connectors")
}

func (r *RateLimiters) SiteIdentityCreateLimiter(subdomain string) *rate.Limiter {
	return r.getOrCreateLimiter(r.siteIdentityCreateRateLimiters, subdomain, "site_identity_create")
}

// SiteReportPrintLimiter is a site's budget of printable reports, each building four months of its reports
func (r *RateLimiters) SiteReportPrintLimiter(subdomain string) *rate.Limiter {
	return r.getOrCreateLimiter(r.siteReportPrintRateLimiters, subdomain, "site_report_print")
}

// SiteBackfillLimiter is a site's connector backfills, one limit for all its connectors, as each backfill can hold a
// send of the workflow runner for 50 seconds and send its connector's host 200 requests
func (r *RateLimiters) SiteBackfillLimiter(subdomain string) *rate.Limiter {
	return r.getOrCreateLimiter(r.siteBackfillRateLimiters, subdomain, "site_backfill")
}

func (r *RateLimiters) SiteDownloadLimiter(subdomain string) *rate.Limiter {
	return r.getOrCreateLimiter(r.siteDownloadRateLimiters, subdomain, "site_download")
}

// SitePushLimiter is a site's budget of pushes, each a request to Apple or Firebase, so a site cannot use the server to
// send them without end
func (r *RateLimiters) SitePushLimiter(subdomain string) *rate.Limiter {
	return r.getOrCreateLimiter(r.sitePushRateLimiters, subdomain, "site_push")
}

// ConnectorSyncLimiter is the syncs of what a connector syncs from, keyed by the connectors package: a Nightscout
// host, however many sites sync from it, or a Dexcom or LibreLinkUp connector
func (r *RateLimiters) ConnectorSyncLimiter(key string) *rate.Limiter {
	return r.getOrCreateLimiter(r.connectorSyncRateLimiters, key, "connector_sync")
}

// SiteUnauthLimiter is one IP's budget on a site before it authenticates: 401s and Socket.IO handshakes and authorizes spend it, not the site's own limit
func (r *RateLimiters) SiteUnauthLimiter(subdomain string, ip string) *rate.Limiter {
	return r.getOrCreateLimiter(r.siteUnauthRateLimiters, subdomain+":"+ipKey(ip), "site_unauth")
}

// SiteLoginAllow spends a login attempt from the IP's limiter and from the name's, kept for a name on a site (a login
// name, or a fixed one as passkeys, recovery and setup use). The IP's is the tight one, against guessing; the name's is
// shared by every IP, so it is far more generous, only capping guessing spread over many IPs, and an IP using up its
// own attempts cannot lock anyone else out of a name. The name's is not spent unless the IP's allows the attempt, nor
// the IP's unless the name's does. Remaining is how many attempts both had before this one.
func (r *RateLimiters) SiteLoginAllow(name string, ip string) (bool, int) {
	ipLimiter := r.getOrCreateLimiter(r.ipLoginRateLimiters, ipKey(ip), "login")
	nameLimiter := r.getOrCreateLimiter(r.userLoginRateLimiters, name, "login_name")

	now := time.Now()
	remaining := max(0, int(min(ipLimiter.TokensAt(now), nameLimiter.TokensAt(now))))
	attempt := ipLimiter.ReserveN(now, 1)
	if attempt.OK() && attempt.DelayFrom(now) == 0 && nameLimiter.AllowN(now, 1) {
		return true, remaining
	}
	attempt.CancelAt(now)
	return false, remaining
}

// RateLimiterStats is how close one kind of rate limiter is to refusing. One is kept for each Per: the server, an IP, a
// site, an identity, a login name or an IP on a site; each refills at PerMinute up to Burst, Scale times the rate of
// the RateSetting named Setting.
type RateLimiterStats struct {
	Name      string  `json:"name"`
	Per       string  `json:"per"`
	Setting   string  `json:"setting"`
	Scale     int     `json:"scale"`
	PerMinute float64 `json:"per_minute"`
	Burst     int     `json:"burst"`
	// Tracked is how many are kept, Limited how many would refuse a request now, and FullestPercent how much of its
	// burst the most used one has spent
	Tracked        int     `json:"tracked"`
	Limited        int     `json:"limited"`
	FullestPercent float64 `json:"fullest_percent"`
}

// Rate is a rate limit: a limiter refills PerMinute a minute, up to Burst
type Rate struct {
	PerMinute float64 `json:"per_minute"`
	Burst     int     `json:"burst"`
}

func (r Rate) limiter() *rate.Limiter { return rate.NewLimiter(rate.Limit(r.PerMinute/60.0), r.Burst) }

// scaled is the rate n times over
func (r Rate) scaled(n int) Rate { return Rate{r.PerMinute * float64(n), r.Burst * n} }

// Valid is a rate that lets requests through, under limits far above any server's
func (r Rate) Valid() bool {
	return r.PerMinute > 0 && r.PerMinute <= 1e9 && r.Burst >= 1 && r.Burst <= 1e9
}

// rateSettings are read under lock as one can change while requests are limited. It is kept by pointer, so a copy of
// the RateLimiters, as a test makes to swap a limiter, has the same.
type rateSettings struct {
	lock     sync.RWMutex
	settings []RateSetting
}

// RateSetting is a rate limit a control admin can change. Its Default is from the env variables named Env, with
// _LIMIT and _BURST, and Rate is what it is now: the Default unless Set by a control admin.
type RateSetting struct {
	Name    string `json:"name"`
	Env     string `json:"env"`
	Default Rate   `json:"default"`
	Rate    Rate   `json:"rate"`
	Set     bool   `json:"set"`
}

func rateDefaults(c ServerConfig) []RateSetting {
	settings := []RateSetting{
		{Name: "global", Env: "GLOBAL_RATE", Default: Rate{float64(c.GlobalRateLimit), c.GlobalRateBurst}},
		{Name: "global_ip", Env: "GLOBAL_IP_PER_MINUTE", Default: Rate{float64(c.GlobalIPPerMinuteLimit), c.GlobalIPPerMinuteBurst}},
		{Name: "site_create", Env: "SITE_CREATE_GLOBAL_PER_MINUTE", Default: Rate{float64(c.SiteCreateGlobalPerMinuteLimit), c.SiteCreateGlobalPerMinuteBurst}},
		{Name: "site_create_ip", Env: "SITE_CREATE_IP_PER_MINUTE", Default: Rate{c.SiteCreateIPPerMinuteLimit, c.SiteCreateIPPerMinuteBurst}},
		{Name: "login", Env: "SITE_LOGIN_PER_MINUTE", Default: Rate{float64(c.SiteLoginPerMinuteLimit), c.SiteLoginPerMinuteBurst}},
		{Name: "site_unauth", Env: "SITE_UNAUTH_PER_MINUTE", Default: Rate{float64(c.SiteUnauthPerMinuteLimit), c.SiteUnauthPerMinuteBurst}},
		{Name: "site_get", Env: "SITE_GET_PER_MINUTE", Default: Rate{float64(c.SiteGETPerMinuteLimit), c.SiteGETPerMinuteBurst}},
		{Name: "site_post", Env: "SITE_POST_PER_MINUTE", Default: Rate{float64(c.SitePOSTPerMinuteLimit), c.SitePOSTPerMinuteBurst}},
		{Name: "site_update_connectors", Env: "SITE_UPDATE_CONNECTORS_PER_MINUTE", Default: Rate{float64(c.SiteUpdateConnectorsPerMinuteLimit), c.SiteUpdateConnectorsPerMinuteBurst}},
		{Name: "site_identity_create", Env: "SITE_IDENTITY_CREATE_PER_MINUTE", Default: Rate{float64(c.SiteIdentityCreatePerMinuteLimit), c.SiteIdentityCreatePerMinuteBurst}},
		{Name: "site_download", Env: "SITE_DOWNLOAD_PER_MINUTE", Default: Rate{float64(c.SiteDownloadPerMinuteLimit), c.SiteDownloadPerMinuteBurst}},
		{Name: "site_push", Env: "SITE_PUSH_PER_MINUTE", Default: Rate{float64(c.SitePushPerMinuteLimit), c.SitePushPerMinuteBurst}},
		{Name: "site_report_print", Env: "SITE_REPORT_PRINT_PER_MINUTE", Default: Rate{float64(c.SiteReportPrintPerMinuteLimit), c.SiteReportPrintPerMinuteBurst}},
		{Name: "site_backfill", Env: "SITE_BACKFILL_PER_MINUTE", Default: Rate{float64(c.SiteBackfillPerMinuteLimit), c.SiteBackfillPerMinuteBurst}},
		{Name: "login_name", Env: "SITE_LOGIN_NAME_PER_MINUTE", Default: Rate{float64(c.SiteLoginNamePerMinuteLimit), c.SiteLoginNamePerMinuteBurst}},
		{Name: "site_post_flagged", Env: "SITE_POST_FLAGGED_PER_MINUTE", Default: Rate{float64(c.SitePOSTFlaggedPerMinuteLimit), c.SitePOSTFlaggedPerMinuteBurst}},
		{Name: "connector_sync", Env: "CONNECTOR_SYNC_PER_MINUTE", Default: Rate{float64(c.ConnectorSyncPerMinuteLimit), c.ConnectorSyncPerMinuteBurst}},
		{Name: "site_email", Env: "SITE_EMAIL_PER_MINUTE", Default: Rate{float64(c.SiteEmailPerMinuteLimit), c.SiteEmailPerMinuteBurst}},
	}
	for i := range settings {
		settings[i].Rate = settings[i].Default
	}
	return settings
}

// rate is the named rate limit's rate now
func (r *RateLimiters) rate(name string) Rate {
	r.rates.lock.RLock()
	defer r.rates.lock.RUnlock()
	return r.rates.settings[slices.IndexFunc(r.rates.settings, func(s RateSetting) bool { return s.Name == name })].Rate
}

// Settings are each rate limit, its env default and its rate now
func (r *RateLimiters) Settings() []RateSetting {
	r.rates.lock.RLock()
	defer r.rates.lock.RUnlock()
	return slices.Clone(r.rates.settings)
}

// SetRates uses the rates a control admin set, by name, in place of the env's, for every limiter kept and made: one
// that is not valid, or is the env's, is left out, so the env's is used. It is the rates set, to keep.
func (r *RateLimiters) SetRates(rates map[string]Rate) map[string]Rate {
	r.rates.lock.Lock()
	set := map[string]Rate{}
	for i, setting := range r.rates.settings {
		given, ok := rates[setting.Name]
		r.rates.settings[i].Set = ok && given.Valid() && given != setting.Default
		r.rates.settings[i].Rate = setting.Default
		if r.rates.settings[i].Set {
			r.rates.settings[i].Rate, set[setting.Name] = given, given
		}
	}
	r.rates.lock.Unlock()
	for _, kind := range r.kinds() {
		current := r.rate(kind.setting).scaled(kind.scale)
		for _, limiter := range kind.limiters {
			limiter.SetLimit(rate.Limit(current.PerMinute / 60.0))
			limiter.SetBurst(current.Burst)
		}
	}
	return set
}

// limiterKind is one kind of rate limiter: what it is named on the rate limits page, what one is kept for, the rate
// limit setting it is limited by, those kept, and how many times the setting's rate they allow, 1 when unset
type limiterKind struct {
	name, per, setting string
	limiters           []*rate.Limiter
	scale              int
}

func (r *RateLimiters) kinds() []limiterKind {
	return []limiterKind{
		{"global", "server", "global", []*rate.Limiter{r.GlobalRateLimiter}, 1},
		{"control", "server", "global", []*rate.Limiter{r.ControlRateLimiter}, 1},
		{"global_ip", "ip", "global_ip", r.globalIPRateLimiters.Values(), 1},
		{"site_create", "server", "site_create", []*rate.Limiter{r.SiteCreateLimiter}, 1},
		{"site_create_ip", "ip", "site_create_ip", r.siteCreateIpLimiter.Values(), 1},
		{"login_name", "login", "login_name", r.userLoginRateLimiters.Values(), 1},
		{"login_ip", "ip", "login", r.ipLoginRateLimiters.Values(), 1},
		{"site_unauth", "site_ip", "site_unauth", r.siteUnauthRateLimiters.Values(), 1},
		{"site_get", "site", "site_get", r.siteGETRateLimiters.Values(), SiteIdentitiesShare},
		{"site_post", "site", "site_post", r.sitePOSTRateLimiters.Values(), SiteIdentitiesShare},
		{"identity_get", "identity", "site_get", r.identityGETRateLimiters.Values(), 1},
		{"identity_post", "identity", "site_post", r.identityPOSTRateLimiters.Values(), 1},
		{"site_update_connectors", "site", "site_update_connectors", r.siteUpdateConnectorsRateLimiters.Values(), 1},
		{"site_identity_create", "site", "site_identity_create", r.siteIdentityCreateRateLimiters.Values(), 1},
		{"site_download", "site", "site_download", r.siteDownloadRateLimiters.Values(), 1},
		{"site_push", "site", "site_push", r.sitePushRateLimiters.Values(), 1},
		{"site_report_print", "site", "site_report_print", r.siteReportPrintRateLimiters.Values(), 1},
		{"site_backfill", "site", "site_backfill", r.siteBackfillRateLimiters.Values(), 1},
		{"site_post_flagged", "site", "site_post_flagged", r.siteFlaggedPOSTRateLimiters.Values(), 1},
		{"connector_sync", "connector", "connector_sync", r.connectorSyncRateLimiters.Values(), 1},
		{"site_email", "server", "site_email", []*rate.Limiter{r.SiteEmailLimiter}, 1},
	}
}

// Stats are how close each kind of rate limiter is to refusing at now, read without spending any
func (r *RateLimiters) Stats(now time.Time) []RateLimiterStats {
	kinds := r.kinds()
	stats := make([]RateLimiterStats, 0, len(kinds))
	for _, kind := range kinds {
		current := r.rate(kind.setting).scaled(kind.scale)
		s := RateLimiterStats{Name: kind.name, Per: kind.per, Setting: kind.setting, Scale: kind.scale, PerMinute: current.PerMinute, Burst: current.Burst, Tracked: len(kind.limiters)}
		for _, limiter := range kind.limiters {
			tokens := limiter.TokensAt(now)
			if tokens < 1 {
				s.Limited++
			}
			if current.Burst > 0 {
				s.FullestPercent = max(s.FullestPercent, min(100, 100*(1-tokens/float64(current.Burst))))
			}
		}
		stats = append(stats, s)
	}
	return stats
}
