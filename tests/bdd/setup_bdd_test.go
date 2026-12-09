package bdd_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mxschmitt/playwright-go"
	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/background"
	"nighttroop.t1d.nz/background/backup_sites"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/migrateup"
	"nighttroop.t1d.nz/server"
	"nighttroop.t1d.nz/tests/dsl/flow"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/s3utils"
	"nighttroop.t1d.nz/utils/security"
	"nighttroop.t1d.nz/utils/testutils"
)

// ownServer is a file that needs a server and databases of its own, from the test config as configure changes it,
// with the values prepare gives the file. Its browser sends its own address, so its attempts do not spend TestSite's
// login limit for 127.0.0.1, whose forwarding is trusted.
type ownServer struct {
	path      string
	address   string
	configure func(*config.ServerConfig)
	prepare   func(*testing.T, *db.ControlDB) map[string]any
}

// ownServers are every file TestOwnServer runs, which TestSite leaves out
var ownServers = []ownServer{
	// A new server, whose control admin is not made yet
	{"setup/first_run.bdd", "192.0.2.10", nil, func(t *testing.T, controlDB *db.ControlDB) map[string]any {
		require.NotEmpty(t, controlDB.SetupCode())
		return map[string]any{"setup_code": controlDB.SetupCode()}
	}},
	// A server whose alert levels are all 0, and disk warns however much is free, so every check warns
	{"resources/alerts.bdd", "192.0.2.11", func(c *config.ServerConfig) {
		c.MemoryAlertPercent, c.DiskAlertPercent, c.CPUPeggedAlertSeconds = 0, 0, 0
		c.DiskAlertFreeGB = 1 << 30
	}, seedDevAdmin},
	// A server set up as a test site, whose every page says so
	{"testsite/banner.bdd", "192.0.2.12", func(c *config.ServerConfig) { c.TestSite = true }, seedDevAdmin},
	// A server allowing 10 sites, 9 of which it has
	{"sitelimit/banner.bdd", "192.0.2.13", func(c *config.ServerConfig) { c.MaxSites = 10 }, func(t *testing.T, controlDB *db.ControlDB) map[string]any {
		seedDevAdmin(t, controlDB)
		for range 9 {
			_, err := controlDB.CreateSite(t.Context())
			require.NoError(t, err)
		}
		return nil
	}},
	// A server with a feedback link, on its home page and every footer
	{"feedback/links.bdd", "192.0.2.14", func(c *config.ServerConfig) { c.FeedbackURL = "https://github.com/grahamjenson/nighttroop/issues" }, seedDevAdmin},
	// A server with four sites unavailable: amissing, whose DB was missing, brokensi, whose DB did not open, migrfail,
	// whose migration 1 failed, with a fixed DB to upload for it, and schemadf, whose schema is not the migrations'
	{"unavailable/banner.bdd", "192.0.2.16", nil, func(t *testing.T, controlDB *db.ControlDB) map[string]any {
		seedDevAdmin(t, controlDB)
		for siteID, reason := range map[string]string{"amissing": db.UnavailableMissing, "brokensi": db.UnavailableCannotOpen} {
			_, err := controlDB.CreateSiteWithID(t.Context(), siteID)
			require.NoError(t, err)
			controlDB.MakeSiteUnavailable(siteID, reason)
		}
		_, err := controlDB.CreateSiteWithID(t.Context(), "migrfail")
		require.NoError(t, err)
		controlDB.MakeSiteUnavailableFor("migrfail", &migrateup.FailedError{DB: "sitedb", Migration: 1, Err: errors.New("no such table")})
		_, err = controlDB.CreateSiteWithID(t.Context(), "schemadf")
		require.NoError(t, err)
		controlDB.MakeSiteUnavailableFor("schemadf", &migrateup.SchemaError{DB: "sitedb", Difference: "it has no a table"})
		// A DB to upload in place of migrfail's, as one got with Download DB and fixed. A test server's site DBs are in
		// memory, so an uploaded file is not read: data/db's tests upload DBs on disk.
		fixed := filepath.Join(t.TempDir(), "migrfail.sqlite")
		require.NoError(t, os.WriteFile(fixed, []byte("SQLite format 3\x00"), 0o600))
		return map[string]any{"fixed_db": fixed}
	}},
	// A server whose S3 lists two backups of bkupsite, an unavailable site, and has neither to download
	{"unavailable/backups.bdd", "192.0.2.17", func(c *config.ServerConfig) {
		c.S3URL, c.Status.S3Working = backupsS3(), true
	}, func(t *testing.T, controlDB *db.ControlDB) map[string]any {
		seedDevAdmin(t, controlDB)
		_, err := controlDB.CreateSiteWithID(t.Context(), "bkupsite")
		require.NoError(t, err)
		controlDB.MakeSiteUnavailable("bkupsite", db.UnavailableCannotOpen)
		return nil
	}},
	// A server with S3, in memory, and archivme, a site no one has used, to disable, archive and restore
	{"control/archive_restore.bdd", "192.0.2.20", nil, func(t *testing.T, controlDB *db.ControlDB) map[string]any {
		seedDevAdmin(t, controlDB)
		testutils.FakeS3(t, controlDB.ServerConfig)
		_, err := controlDB.CreateSiteWithID(t.Context(), "archivme")
		require.NoError(t, err)
		return nil
	}},
	// A server that started without S3, as S3 was not working and its control DB was there
	{"s3down/banner.bdd", "192.0.2.18", func(c *config.ServerConfig) { c.Status.S3Down = true }, seedDevAdmin},
	// A server that turned S3 off at start, as its control DB is not the one replicated in S3
	{"s3off/banner.bdd", "192.0.2.19", func(c *config.ServerConfig) { c.Status.S3Off = config.S3OffConflict }, seedDevAdmin},
	// The same, with keepsite, a site no one has used, to disable and try to archive
	{"s3off/archive.bdd", "192.0.2.27", func(c *config.ServerConfig) { c.Status.S3Off = config.S3OffConflict }, func(t *testing.T, controlDB *db.ControlDB) map[string]any {
		seedDevAdmin(t, controlDB)
		_, err := controlDB.CreateSiteWithID(t.Context(), "keepsite")
		require.NoError(t, err)
		return nil
	}},
	// A server that sends email, through a Resend that takes every one
	{"email/account.bdd", "192.0.2.21", func(c *config.ServerConfig) {
		resend := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		c.ResendAPIKey, c.ResendFrom, c.ResendAPIURL = "re_key", "Nighttroop <hello@nt.example.com>", resend.URL
	}, seedDevAdmin},
	{"email/control_account.bdd", "192.0.2.25", func(c *config.ServerConfig) {
		resend := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		c.ResendAPIKey, c.ResendFrom, c.ResendAPIURL = "re_key", "Nighttroop <hello@nt.example.com>", resend.URL
	}, seedDevAdmin},
	// A server that sends email, whose admin's email, sam@example.com, is verified, through a Resend that redirects
	// its /link to the last link it was sent
	{"email/control_recover.bdd", "192.0.2.26", func(c *config.ServerConfig) {
		c.ResendAPIKey, c.ResendFrom, c.ResendAPIURL = "re_key", "Nighttroop <hello@nt.example.com>", lastLinkResend
	}, seedVerifiedAdmin},
	// A server that sends email, with one site, emailsit, whose email is verified
	{"siteemail/control.bdd", "192.0.2.22", func(c *config.ServerConfig) {
		resend := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		c.ResendAPIKey, c.ResendFrom, c.ResendAPIURL = "re_key", "Nighttroop <hello@nt.example.com>", resend.URL
	}, seedVerifiedSite},
	// A server whose Resend has two sent emails: one to emailsit's address, and one to an address no site has, and an
	// older one after them
	{"sentemail/list.bdd", "192.0.2.24", func(c *config.ServerConfig) {
		resend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/emails":
				if r.URL.Query().Get("after") == "e1" {
					_, _ = w.Write([]byte(`{"has_more": false, "data": [{"id": "e0", "to": ["sam@example.com"], "subject": "Verify the email of your Nighttroop site", "created_at": "2026-11-20T10:00:00Z", "last_event": "opened"}]}`))
					return
				}
				_, _ = w.Write([]byte(`{"has_more": true, "data": [{"id": "e2", "to": ["sam@example.com"], "subject": "Your Nighttroop site will be archived", "created_at": "2026-11-25 22:13:42.674981+00", "last_event": "delivered"},
					{"id": "e1", "to": ["pat@other.example.org"], "subject": "Verify the email of your Nighttroop site", "created_at": "2026-11-24T10:00:00Z", "last_event": "bounced"}]}`))
			case "/emails/e1":
				_, _ = w.Write([]byte(`{"id": "e1", "to": ["pat@other.example.org"]}`))
			}
		}))
		c.ResendAPIKey, c.ResendFrom, c.ResendAPIURL = "re_key", "Nighttroop <hello@nt.example.com>", resend.URL+"/emails"
	}, seedVerifiedSite},
	// A server with one site, nearlimt, that holds 19000 KB of the 20480 KB a site may: near its storage limit
	{"storage/banner.bdd", "192.0.2.23", nil, func(t *testing.T, controlDB *db.ControlDB) map[string]any {
		seedDevAdmin(t, controlDB)
		site, err := controlDB.CreateSiteWithID(t.Context(), "nearlimt")
		require.NoError(t, err)
		require.NoError(t, controlDB.Queries.UpdateSiteDBSize(t.Context(), controldb.UpdateSiteDBSizeParams{ID: "nearlimt", EstimatedDbSizeKb: new(int64(19000))}))
		return map[string]any{"admin_password": site.AdminPassword}
	}},
	// A server with keys of its own, as a promote changes them: KEY_SETS and one added generation, KEY_SET_2027A
	{"control/keys.bdd", "192.0.2.40", func(c *config.ServerConfig) {
		c.Security = security.NewSecurityConfig("", consts.Test, c.HostName, false)
	}, func(t *testing.T, controlDB *db.ControlDB) map[string]any {
		seedDevAdmin(t, controlDB)
		require.NoError(t, controlDB.ServerConfig.Security.UseKeySets(testutils.KeyGenerations(t, "2027A"), security.KeySets{}))
		return nil
	}},
	// The same, with two sites, to move the stored secrets of each and of the control plane to a promoted generation.
	// A move reads one secret at a time and waits a second after each, so the page shows it running.
	{"control/keys_migrate.bdd", "192.0.2.41", func(c *config.ServerConfig) {
		c.Security = security.NewSecurityConfig("", consts.Test, c.HostName, false)
	}, func(t *testing.T, controlDB *db.ControlDB) map[string]any {
		seedDevAdmin(t, controlDB)
		for _, site := range []string{"alphasit", "betasite"} {
			_, err := controlDB.CreateSiteWithID(t.Context(), site)
			require.NoError(t, err)
		}
		require.NoError(t, controlDB.ServerConfig.Security.UseKeySets(testutils.KeyGenerations(t, "2027A"), security.KeySets{}))
		db.KeyMigrateBatch, db.KeyMigratePause = 1, time.Second
		return nil
	}},
	// The same, with S3 in memory, and a backup in S3 of each of two sites that KEY_SETS encrypted: alphasit is live,
	// and betasite is archived. A move of backups waits a second after each one it writes again.
	{"control/keys_backups.bdd", "192.0.2.42", func(c *config.ServerConfig) {
		c.Security = security.NewSecurityConfig("", consts.Test, c.HostName, false)
	}, func(t *testing.T, controlDB *db.ControlDB) map[string]any {
		seedDevAdmin(t, controlDB)
		s3 := testutils.FakeS3(t, controlDB.ServerConfig)
		for _, site := range []string{"alphasit", "betasite"} {
			_, err := controlDB.CreateSiteWithID(t.Context(), site)
			require.NoError(t, err)
		}
		require.NoError(t, controlDB.ServerConfig.Security.UseKeySets(testutils.KeyGenerations(t, "2027A"), security.KeySets{}))
		backup_sites.SetupBackupSiteJob(controlDB, controlDB.ServerConfig, s3).BackupSitesNotUploaded(t.Context())
		require.NoError(t, controlDB.ArchiveSite(t.Context(), "betasite", s3.UploadFilesToS3))
		db.KeyMigratePause = time.Second
		return nil
	}},
	// A server with no site banners
	{"banners/empty.bdd", "192.0.2.28", nil, seedDevAdmin},
	// A server run by another operator, with its own support email
	{"operator/legal.bdd", "192.0.2.15", func(c *config.ServerConfig) {
		c.OperatorName, c.SupportEmail = "Example Health Trust", "help@example.org"
	}, seedDevAdmin},
}

func seedDevAdmin(t *testing.T, controlDB *db.ControlDB) map[string]any {
	require.NoError(t, controlDB.SeedDevAdmin(t.Context()))
	return nil
}

// seedVerifiedSite makes the control admin and one site, emailsit, whose email, sam@example.com, is verified
func seedVerifiedSite(t *testing.T, controlDB *db.ControlDB) map[string]any {
	seedDevAdmin(t, controlDB)
	_, err := controlDB.CreateSiteWithID(t.Context(), "emailsit")
	require.NoError(t, err)
	emailEnc, err := controlDB.ServerConfig.Security.EncryptFor(security.PurposeSiteEmail, "emailsit", "sam@example.com")
	require.NoError(t, err)
	require.NoError(t, controlDB.Queries.UpdateSiteEmail(t.Context(), controldb.UpdateSiteEmailParams{ID: "emailsit", EmailEnc: &emailEnc}))
	verified, err := controlDB.Queries.VerifySiteEmail(t.Context(), controldb.VerifySiteEmailParams{ID: "emailsit", EmailEnc: &emailEnc})
	require.NoError(t, err)
	require.EqualValues(t, 1, verified)
	return nil
}

// seedVerifiedAdmin makes the control admin, whose email, sam@example.com, is verified
func seedVerifiedAdmin(t *testing.T, controlDB *db.ControlDB) map[string]any {
	seedDevAdmin(t, controlDB)
	admin, err := controlDB.Queries.GetControlIdentity(t.Context(), controldb.GetControlIdentityParams{Name: "admin"})
	require.NoError(t, err)
	emailEnc, err := controlDB.ServerConfig.Security.EncryptFor(security.PurposeControlEmail, "", "sam@example.com")
	require.NoError(t, err)
	require.NoError(t, controlDB.Queries.UpdateControlIdentityEmail(t.Context(), controldb.UpdateControlIdentityEmailParams{ID: admin.ID, EmailEnc: &emailEnc}))
	verified, err := controlDB.Queries.VerifyControlIdentityEmail(t.Context(), controldb.VerifyControlIdentityEmailParams{ID: admin.ID, EmailEnc: &emailEnc})
	require.NoError(t, err)
	require.EqualValues(t, 1, verified)
	return map[string]any{"resend_url": lastLinkResend}
}

// lastLinkResend is a stand in for Resend that takes every email, and redirects GET /link to the last link one had,
// waiting a while for one, as an email is sent after its request is answered
var lastLinkResend = func() string {
	links := make(chan string, 10)
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var email struct{ Text string }
			_ = json.NewDecoder(r.Body).Decode(&email)
			if link := regexp.MustCompile(`http\S+/login/recover/password\?\S+`).FindString(email.Text); link != "" {
				links <- link
			}
			return
		}
		select {
		case link := <-links:
			http.Redirect(w, r, link, http.StatusFound)
		case <-time.After(5 * time.Second):
			http.NotFound(w, r)
		}
	})).URL
}()

// TestOwnServer runs each of the ownServers, one at a time, on one browser. A file's test is
// TestOwnServer/<folder>/<file>, so run one with -run 'TestOwnServer/setup'.
func TestOwnServer(t *testing.T) {
	pw, err := playwright.Run()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pw.Stop() })
	browser, err := pw.Chromium.Launch()
	require.NoError(t, err)
	t.Cleanup(func() { _ = browser.Close() })

	for _, own := range ownServers {
		root, _, _ := strings.Cut(own.path, "/")
		t.Run(root, func(t *testing.T) { runOnOwnServer(t, browser, root, own) })
	}
}

// runOnOwnServer runs one of the ownServers' files in a new browser context, against a server of its own
func runOnOwnServer(t *testing.T, browser playwright.Browser, root string, own ownServer) {
	// The test config is loaded once for every test here, with the login burst TestMain sets for TestSite
	config := *testutils.GetTestServerConfig()
	if own.configure != nil {
		own.configure(&config)
	}
	controlDB, err := db.NewControlDB(context.Background(), &config)
	require.NoError(t, err)
	values := own.prepare(t, controlDB)
	backgroundJobs := background.NewBackGroundManager(controlDB, &config, s3utils.NewS3Client(&config))

	ts := httptest.NewServer(server.WithCrossOriginProtection(server.GetMainHandler(controlDB, &config)))
	t.Cleanup(ts.Close)
	u, err := url.Parse(ts.URL)
	require.NoError(t, err)
	config.HostName = "localhost"
	config.HostPort, err = strconv.Atoi(u.Port())
	require.NoError(t, err)

	browserContext, err := browser.NewContext(playwright.BrowserNewContextOptions{Locale: playwright.String("en"), TimezoneId: playwright.String("UTC"),
		DeviceScaleFactor: playwright.Float(flow.ScreenshotScale),
		ExtraHttpHeaders:  map[string]string{"X-Forwarded-For": own.address}})
	require.NoError(t, err)
	browserContext.SetDefaultTimeout(1000)
	actionContext := map[string]any{
		"server_url":  ts.URL,
		"scheme":      "http",
		"host":        fmt.Sprintf("localhost:%d", config.HostPort),
		"control_url": strings.Replace(ts.URL, "127.0.0.1", "control.localhost", 1),
	}
	for key, value := range values {
		actionContext[key] = value
	}
	RunTheActionFileAsATest(t, root, own.path, ts, browserContext, backgroundJobs, actionContext)
	browserContext.Close()
}

// backupsS3 is a stand in for S3 that lists two versions of whatever backup it is asked for, and has no object to
// download, so a restore of either fails
func backupsS3() string {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := r.URL.Query()["versions"]; ok {
			key := r.URL.Query().Get("prefix")
			_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<ListVersionsResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>bucket</Name><IsTruncated>false</IsTruncated>
<Version><Key>%[1]s</Key><VersionId>newest</VersionId><IsLatest>true</IsLatest><LastModified>2026-11-17T10:00:00.000Z</LastModified><Size>1536000</Size></Version>
<Version><Key>%[1]s</Key><VersionId>older</VersionId><IsLatest>false</IsLatest><LastModified>2026-11-17T09:00:00.000Z</LastModified><Size>1484000</Size></Version>
</ListVersionsResult>`, key)
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><Error><Code>NoSuchKey</Code><Message>no</Message></Error>`))
	})).URL
}
