package api_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/clients/nightscout_client"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/models/controlmodels"
	"nighttroop.t1d.nz/server"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/s3utils"
	"nighttroop.t1d.nz/utils/security"
	"nighttroop.t1d.nz/utils/testutils"
)

// rollSite is a site on a server with keys of its own, which a test rolls, and S3 in memory: KEY_SETS, and the
// generations 2027A, the primary when the site is made, and 2028A, which a test adds. The site has all that the keys
// encrypt or sign: an admin with TOTP, a carer with a password, the Nightscout tokens of the PWD phone and of followers, a Nightscout
// connector, a push credential and the phone's registration, and a backup in S3.
type rollSite struct {
	*eventsSite
	s3           *s3utils.S3Client
	registration int64
	backups      map[string]string // each backup's object key, and what it holds
	// KEY_SETS, 2027A and 2028A
	generations []*security.Generation
}

func newRollSite(t *testing.T) *rollSite {
	fakeApplePush(t)
	cfg := *testutils.GetTestServerConfig()
	// Its own keys, as the config's are every test's: test mode starts with the development keys
	cfg.Security = security.NewSecurityConfig("", consts.Test, cfg.HostName, false)
	// Its own rate limiters, so that its many sign ins do not spend those of the tests after it
	cfg.RateLimiters = config.NewRateLimiters(cfg)
	s3 := testutils.FakeS3(t, &cfg)
	controlDB, err := db.NewControlDB(t.Context(), &cfg)
	require.NoError(t, err)
	generations := testutils.KeyGenerations(t, "2027A", "2028A")
	require.NoError(t, cfg.Security.UseKeySets(generations[:2], security.KeySets{Primary: "2027A"}))
	require.NoError(t, controlDB.SeedDevAdmin(t.Context()))
	site, err := controlDB.CreateSite(t.Context())
	require.NoError(t, err)
	router := server.GetMainHandler(controlDB, &cfg)
	ts := httptest.NewServer(router)
	t.Cleanup(ts.Close)
	s := &rollSite{eventsSite: &eventsSite{t: t, config: &cfg, controlDB: controlDB, site: site, router: router, client: testutils.HostClient(ts)},
		s3: s3, backups: map[string]string{}, generations: generations}

	s.created(consts.FIRST_ADMIN_NAME, consts.IdentityRoleAdmin, "/settings/identities", `{"name": "nana", "role": "user"}`)
	resp := s.request(consts.FIRST_ADMIN_NAME, consts.IdentityRoleAdmin, http.MethodPost, "/settings/connectors/nightscout",
		fmt.Sprintf(`{"url_or_username": %q, "password": "a-token", "enabled": false}`, nightscout_client.TestValidURL))
	require.Equal(t, http.StatusOK, resp.StatusCode)
	s.created(consts.FIRST_ADMIN_NAME, consts.IdentityRoleAdmin, "/settings/push-credentials",
		fmt.Sprintf(`{"name": "loop", "provider": "apns", "team_or_project_id": "TEAM123456", "key_id": "ABC123DEFG", "apps": ["loop"], "secret": %q}`, testAPNsKey))
	s.registration = s.created(consts.FIRST_PWD_NAME, consts.IdentityRoleDevicePWDPhone, "/settings/push-registrations",
		fmt.Sprintf(`{"app": "loop", "provider": "apns", "bundle_id": "com.TEAM123456.loopkit.Loop", "production": true, "token": %q}`, strings.Repeat("a1", 32)))
	s.backup("made with the first key")
	return s
}

// created is the ID of what the identity creates at the site's path
func (s *rollSite) created(identity string, role consts.IdentityRole, path, body string) int64 {
	resp := s.request(identity, role, http.MethodPost, path, body)
	raw, err := io.ReadAll(resp.Body)
	require.NoError(s.t, err)
	require.Equal(s.t, http.StatusCreated, resp.StatusCode, "%s: %s", path, raw)
	var created struct {
		Result struct {
			ID int64 `json:"id"`
		} `json:"result"`
	}
	require.NoError(s.t, json.Unmarshal(raw, &created))
	return created.Result.ID
}

// backup uploads a backup holding content, encrypted with the primary generation's file key, as a site's backup is
func (s *rollSite) backup(content string) {
	key := sitedb.GetS3SitePath(fmt.Sprintf("backup%03d", len(s.backups)), s.config)
	path := filepath.Join(s.t.TempDir(), "site.sqlite")
	require.NoError(s.t, os.WriteFile(path, []byte(content), 0o600))
	require.NoError(s.t, s.s3.UploadFilesToS3(s.t.Context(), key, s3utils.SiteRetention, []string{path}))
	s.backups[key] = content
}

// useKeySets gives the server KEY_SETS and the generations with the names, the last of them the primary, as a start
// with those KEY_SET_<NAME> does when the control DB records that primary
func (s *rollSite) useKeySets(names ...string) {
	generations := []*security.Generation{s.generations[0]}
	for _, generation := range s.generations[1:] {
		if slices.Contains(names, generation.Name) {
			generations = append(generations, generation)
		}
	}
	require.NoError(s.t, s.config.Security.UseKeySets(generations, security.KeySets{Primary: names[len(names)-1]}))
}

// backupsNotRead checks that no backup made so far is read, as its generation's file key is not there, and forgets them
func (s *rollSite) backupsNotRead() {
	for key := range s.backups {
		_, _, err := s.s3.DownloadFilesFromS3(s.t.Context(), key, filepath.Join(s.t.TempDir(), "restored"))
		require.Error(s.t, err, "a backup is read only with the generation that encrypted it")
	}
	s.backups = map[string]string{}
}

// status is the status of a request to the URL, with the body and headers if any
func (s *rollSite) status(method, url, body string, headers ...string) int {
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	require.NoError(s.t, err)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := s.client.Do(req)
	require.NoError(s.t, err)
	defer resp.Body.Close()
	return resp.StatusCode
}

// signIn is the status of a sign in to the site, and the JWT it gives
func (s *rollSite) signIn(name, password, totp string) (int, string) {
	resp, err := s.client.Post("http://"+s.site.SiteDB.Subdomain+".localhost/login", "application/json",
		strings.NewReader(fmt.Sprintf(`{"name": %q, "password": %q, "totp": %q}`, name, password, totp)))
	require.NoError(s.t, err)
	defer resp.Body.Close()
	var signedIn struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&signedIn)
	return resp.StatusCode, signedIn.Token
}

// phoneStatus is the status of the PWD phone's read of the site's Nightscout API with the token it was given when the
// site was made, as AAPS sends it, and with the token's SHA1 as its API secret, as xDrip+ sends it
func (s *rollSite) phoneStatus() (int, int) {
	nightscout := "http://" + s.site.SiteDB.Subdomain + ".ns.localhost/api/v1/entries.json"
	return s.status(http.MethodGet, nightscout+"?token="+s.site.PwdNSToken, ""),
		s.status(http.MethodGet, nightscout, "", "api-secret", security.NightscoutTokenSHA1(s.site.PwdNSToken))
}

// followerStatus is the status of a follower's read of the site's Nightscout API with a JWT its app asks for with the
// read only Nightscout token it was given when the site was made, as AAPSClient and Nightscout's own followers do
func (s *rollSite) followerStatus() int {
	nightscout := "http://" + s.site.SiteDB.Subdomain + ".ns.localhost/api/"
	resp, err := s.client.Get(nightscout + "v2/authorization/request/" + s.site.ReadOnlyNSToken)
	require.NoError(s.t, err)
	defer resp.Body.Close()
	var authorization struct {
		Token string `json:"token"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&authorization) != nil {
		return resp.StatusCode
	}
	return s.status(http.MethodGet, nightscout+"v1/entries.json", "", "Authorization", "Bearer "+authorization.Token)
}

// works checks all of the site that the keys encrypt or sign works, at stage
func (s *rollSite) works(stage string) {
	t, site := s.t, "http://"+s.site.SiteDB.Subdomain+".localhost"
	status, _ := s.signIn(consts.FIRST_ADMIN_NAME, s.site.AdminPassword, "123123")
	require.Equal(t, http.StatusOK, status, "%s: the admin signs in with a TOTP code", stage)
	status, carer := s.signIn("nana", "password", "")
	require.Equal(t, http.StatusOK, status, "%s: a carer signs in with a password", stage)
	require.Equal(t, http.StatusOK, s.status(http.MethodGet, site+"/settings/account", "", "Authorization", "Bearer "+carer), "%s: the carer's sign in is good", stage)
	require.Equal(t, http.StatusOK, s.status(http.MethodPost, "http://control.localhost/login",
		fmt.Sprintf(`{"name": %q, "password": "password", "totp": "123123"}`, consts.FIRST_ADMIN_NAME)), "%s: the control admin signs in with a TOTP code", stage)

	token, sha1 := s.phoneStatus()
	require.Equal(t, http.StatusOK, token, "%s: the phone's Nightscout token", stage)
	require.Equal(t, http.StatusOK, sha1, "%s: the SHA1 of the phone's Nightscout token", stage)
	require.Equal(t, http.StatusOK, s.followerStatus(), "%s: a follower's app signs in with the read only Nightscout token", stage)

	// The connector's URL is decrypted to show it, and its token as a sync decrypts it
	resp := s.request(consts.FIRST_ADMIN_NAME, consts.IdentityRoleAdmin, http.MethodGet, "/settings/connectors", "")
	connectors, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Contains(t, string(connectors), nightscout_client.TestValidURL, "%s: the connector's URL", stage)
	connector, err := s.controlDB.Queries.GetConnector(t.Context(), controldb.GetConnectorParams{Type: consts.ConnectorTypeNightscout, SiteID: s.site.SiteDB.Subdomain})
	require.NoError(t, err)
	password, err := s.config.Security.DecryptFor(security.PurposeConnector, connector.SiteID, *connector.PasswordEnc)
	require.NoError(t, err, "%s: the connector's token", stage)
	require.Equal(t, "a-token", password)

	// A test push decrypts the push credential's key and the registration's token
	require.Equal(t, http.StatusOK, s.request(consts.FIRST_PWD_NAME, consts.IdentityRoleDevicePWDPhone, http.MethodPost,
		fmt.Sprintf("/settings/push-registrations/%d/test", s.registration), "").StatusCode, "%s: a push to the phone", stage)

	for key, content := range s.backups {
		out := filepath.Join(t.TempDir(), "restored")
		_, found, err := s.s3.DownloadFilesFromS3(t.Context(), key, out)
		require.NoError(t, err, "%s: the backup %s", stage, content)
		require.True(t, found)
		restored, err := os.ReadFile(filepath.Join(out, "site.sqlite"))
		require.NoError(t, err)
		require.Equal(t, content, string(restored))
	}
}

// A move of the stored secrets reads two at a time, so that a test's few secrets are more than one batch
func init() { db.KeyMigrateBatch, db.KeyMigratePause = 2, time.Millisecond }

// keys is the Keys page as the control admin reads it
func (s *rollSite) keys() controlmodels.Keys {
	status, body := s.control(consts.ControlRoleAdmin, consts.FIRST_ADMIN_NAME, http.MethodGet, "/keys")
	require.Equal(s.t, http.StatusOK, status, body)
	var keys struct{ Result controlmodels.Keys }
	require.NoError(s.t, json.Unmarshal([]byte(body), &keys), body)
	return keys.Result
}

// migrate is a move of stored secrets to the primary generation, which the control admin starts on the Keys page with
// the button that posts to the path, once it has ended
func (s *rollSite) migrate(path string) security.KeyMigration {
	status, body := s.control(consts.ControlRoleAdmin, consts.FIRST_ADMIN_NAME, http.MethodPost, path)
	require.Equal(s.t, http.StatusOK, status, body)
	var migration *security.KeyMigration
	require.Eventually(s.t, func() bool {
		migration = s.keys().Migration
		return !migration.Running
	}, 20*time.Second, 5*time.Millisecond)
	return *migration
}

// migrated is how many stored secrets Migrate control and then Migrate all sites moved, and the secrets that no
// generation decrypts, which they leave
func (s *rollSite) migrated() (int, []string, error) {
	control, sites := s.migrate("/keys/migrate/control"), s.migrate("/keys/migrate/sites")
	require.False(s.t, control.Stopped || sites.Stopped)
	_, unreadable, err := s.controlDB.StoredSecretsByGeneration(s.t.Context())
	return control.Moved + sites.Moved, unreadable, err
}

// underOldKeys are the stored secrets not encrypted with the primary generation's key
func (s *rollSite) underOldKeys() []string {
	rows, err := s.controlDB.Queries.GetSecretsByKeyPrefix(s.t.Context(), controldb.GetSecretsByKeyPrefixParams{Prefix: s.config.Security.PrimaryKeyPrefix(), Limit: 1000})
	require.NoError(s.t, err)
	kinds := []string{}
	for _, row := range rows {
		kinds = append(kinds, row.Kind)
	}
	return kinds
}

// The stored secrets of the control admin and the site, by the column each is in
var rollSiteSecrets = []string{"control_identities.totp_secret_enc", "push_credentials.secret_enc", "push_registrations.token_enc",
	"site_connectors.password_enc", "site_connectors.url_or_username_enc", "site_identities.totp_secret_enc"}

// Rolling to a new generation of keys (docs/deploy/roll_keys.md) takes nothing away. Sign in, the Nightscout tokens of
// the phone and of followers, the connector, pushes and backups work with the old generation, with the new one added,
// with it the primary, and once the stored secrets are encrypted again. Every generation is kept forever. If the old
// one is lost by mistake after that, only a sign in from before the roll ends, and a backup the old one encrypted is
// not read until it is set again: no job writes a backup again.
func TestRollingKeySets(t *testing.T) {
	s := newRollSite(t)
	s.works("the old generation")
	status, before := s.signIn(consts.FIRST_ADMIN_NAME, s.site.AdminPassword, "123123")
	require.Equal(t, http.StatusOK, status)
	signedIn := func(jwt string) int {
		return s.status(http.MethodGet, "http://"+s.site.SiteDB.Subdomain+".localhost/settings/account", "", "Authorization", "Bearer "+jwt)
	}
	require.Empty(t, s.underOldKeys())

	// KEY_SET_2028A is added, and 2027A is still the primary: nothing changes
	s.useKeySets("2028A", "2027A")
	require.Empty(t, s.underOldKeys())
	moved, unreadable, err := s.migrated()
	require.NoError(t, err)
	require.Empty(t, unreadable)
	require.Zero(t, moved, "with a generation added there is nothing to move")
	s.works("the new generation added")

	// 2028A is the primary: it encrypts and signs, and the old generation still decrypts and verifies
	s.useKeySets("2027A", "2028A")
	require.Equal(t, rollSiteSecrets, s.underOldKeys())
	s.works("the new generation the primary")
	require.Equal(t, http.StatusOK, signedIn(before), "a sign in from before the roll is still good")
	// What is saved now is encrypted with the new generation, beside the rest under the old one
	s.created(consts.FIRST_ADMIN_NAME, consts.IdentityRoleAdmin, "/settings/identities", `{"name": "papa", "role": "admin"}`)
	require.Equal(t, rollSiteSecrets, s.underOldKeys())

	// The stored secrets are encrypted again: all of them, once
	moved, unreadable, err = s.migrated()
	require.NoError(t, err)
	require.Empty(t, unreadable)
	require.Equal(t, len(rollSiteSecrets), moved)
	require.Empty(t, s.underOldKeys())
	moved, unreadable, err = s.migrated()
	require.NoError(t, err)
	require.Empty(t, unreadable)
	require.Zero(t, moved, "a second run has nothing to move")
	s.works("the stored secrets encrypted again")
	require.Equal(t, http.StatusOK, signedIn(before))

	// KEY_SET_2027A is lost by mistake. The backup it encrypted is not read: no job writes a backup again. The
	// phone's token still works, though the server can no longer decrypt it
	s.useKeySets("2028A")
	s.backupsNotRead()
	s.backup("made with the new generation")
	_, _, _, _, err = s.config.Security.SplitNightscoutTokenForIdentity(s.site.PwdNSToken)
	require.Error(t, err, "the phone's token was encrypted with the lost generation")
	s.works("the old generation lost")
	require.Equal(t, http.StatusUnauthorized, signedIn(before), "a sign in from before the roll ends with its generation")

	// A token an identity no longer has is still refused
	_, err = s.controlDB.ResetSiteIdentityPassword(t.Context(), s.pwdPhone(), "test")
	require.NoError(t, err)
	token, sha1 := s.phoneStatus()
	require.Equal(t, http.StatusUnauthorized, token, "the phone's old token, after its password was reset")
	require.Equal(t, http.StatusUnauthorized, sha1)
}

// pwdPhone is the site's PWD phone identity
func (s *rollSite) pwdPhone() *controldb.SiteIdentity {
	identity, err := s.controlDB.Queries.GetSiteIdentity(s.t.Context(), controldb.GetSiteIdentityParams{SiteID: s.site.SiteDB.Subdomain, Name: consts.FIRST_PWD_NAME})
	require.NoError(s.t, err)
	return identity
}

// A generation lost by mistake before the stored secrets were encrypted again loses nothing: each secret that cannot
// be read is named and left as it is, and is read again, and moved, once its KEY_SET_<NAME> is back. The phone's
// Nightscout token works all the while.
func TestOldKeysLostByMistake(t *testing.T) {
	s := newRollSite(t)

	s.useKeySets("2028A")
	moved, unreadable, err := s.migrated()
	require.NoError(t, err)
	require.Zero(t, moved)
	require.Len(t, unreadable, len(rollSiteSecrets))
	for i, kind := range rollSiteSecrets {
		require.Contains(t, unreadable[i], kind)
	}
	require.Contains(t, strings.Join(unreadable, "\n"), fmt.Sprintf(`site_connectors.password_enc (site %q, row 0, connector "nightscout")`, s.site.SiteDB.Subdomain))
	status, _ := s.signIn(consts.FIRST_ADMIN_NAME, s.site.AdminPassword, "123123")
	require.Equal(t, http.StatusUnauthorized, status, "the admin's TOTP secret cannot be read")
	token, sha1 := s.phoneStatus()
	require.Equal(t, http.StatusOK, token, "the phone's Nightscout token")
	require.Equal(t, http.StatusOK, sha1)
	require.Equal(t, http.StatusOK, s.followerStatus(), "a follower's app")

	s.useKeySets("2027A", "2028A")
	moved, unreadable, err = s.migrated()
	require.NoError(t, err)
	require.Empty(t, unreadable)
	require.Equal(t, len(rollSiteSecrets), moved)
	s.works("the old generation put back")
	s.useKeySets("2028A")
	s.backupsNotRead()
	s.works("the old generation lost after the secrets were encrypted again")
}
