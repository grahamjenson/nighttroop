package api_test

import (
	"fmt"
	"math"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/logsdb"
	"nighttroop.t1d.nz/data/sql/sqltiming"
	"nighttroop.t1d.nz/models/controlmodels"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/security"
	"nighttroop.t1d.nz/utils/testutils"
)

// What each column of stored secrets is encrypted for
var secretPurposes = map[string]security.Purpose{
	"control_identities.totp_secret_enc": security.PurposeTOTP, "control_identities.email_enc": security.PurposeControlEmail,
	"sites.email_enc": security.PurposeSiteEmail, "site_identities.totp_secret_enc": security.PurposeTOTP,
	"push_credentials.secret_enc": security.PurposePushSecret, "push_registrations.token_enc": security.PurposePushToken,
	"site_connectors.url_or_username_enc": security.PurposeConnector, "site_connectors.password_enc": security.PurposeConnector,
}

// ciphertexts are the stored secrets of the site, or with "" of no site, as they are stored, by where each is
func (s *rollSite) ciphertexts(site string) map[string]string {
	rows, err := s.controlDB.Queries.GetSecretsByKeyPrefix(s.t.Context(), controldb.GetSecretsByKeyPrefixParams{SiteID: &site, Limit: 1000})
	require.NoError(s.t, err)
	ciphertexts := map[string]string{}
	for _, row := range rows {
		ciphertexts[fmt.Sprint(row.Kind, " ", row.SiteID, " ", row.RowID, " ", row.Type)] = row.Enc
	}
	return ciphertexts
}

// plaintexts are the stored secrets that the server decrypts, decrypted, by where each is
func (s *rollSite) plaintexts() map[string]string {
	rows, err := s.controlDB.Queries.GetSecretsByKeyPrefix(s.t.Context(), controldb.GetSecretsByKeyPrefixParams{Limit: 1000})
	require.NoError(s.t, err)
	plaintexts := map[string]string{}
	for _, row := range rows {
		if plaintext, err := s.config.Security.DecryptFor(secretPurposes[row.Kind], row.SiteID, row.Enc); err == nil {
			plaintexts[fmt.Sprint(row.Kind, " ", row.SiteID, " ", row.RowID, " ", row.Type)] = plaintext
		}
	}
	return plaintexts
}

// migratedEvents are the attributes of the events of moves of stored secrets, newest first
func (s *rollSite) migratedEvents() []string {
	events, err := s.controlDB.Logs.Queries.SearchEvents(s.t.Context(), logsdb.SearchEventsParams{Type: new("key_set_migrated"), Limit: 20})
	require.NoError(s.t, err)
	attributes := []string{}
	for _, event := range events {
		attributes = append(attributes, *event.Attributes)
	}
	return attributes
}

// promoted is the server after the control admin promotes the generation on the Keys page
func (s *rollSite) promoted(generation string) {
	status, body := s.control(consts.ControlRoleAdmin, consts.FIRST_ADMIN_NAME, http.MethodPost, "/keys/"+generation+"/promote")
	require.Equal(s.t, http.StatusOK, status, body)
}

// recorded2027A is a server with KEY_SETS, 2027A, which the control DB records as the primary, and 2028A
func recorded2027A(t *testing.T) *rollSite {
	s := newRollSite(t)
	require.NoError(t, s.controlDB.Queries.UpdateKeySets(t.Context(), controldb.UpdateKeySetsParams{KeySetsJson: `{"primary":"2027A"}`}))
	require.NoError(t, s.config.Security.UseKeySets(s.generations, security.KeySets{Primary: "2027A"}))
	return s
}

// A control admin moves stored secrets to the primary generation on the Keys page (docs/deploy/roll_keys.md), with
// three actions: one site, all sites, and the control plane. Each moves only its own secrets, and leaves each other
// ciphertext as it is. The page shows how many secrets each has and the primary's share. A move changes only the
// ciphertexts: each secret decrypts to what it was, a verified email stays verified, no one is signed out, and sign
// ins, connectors and pushes work. Secrets that no generation decrypts, which sort first and are more than a batch,
// are left and do not stop it. A second move moves nothing. A read only admin, and a move while one runs, are
// refused and change nothing.
func TestMigrateSecrets(t *testing.T) {
	s := recorded2027A(t)
	sec, admin, q, siteID := s.config.Security, consts.FIRST_ADMIN_NAME, s.controlDB.Queries, s.site.SiteDB.Subdomain
	prefix2027, prefix2028 := s.generations[1].EncryptionKeyPrefixes()[0], s.generations[2].EncryptionKeyPrefixes()[0]

	// The site has a verified email. The server has two more sites.
	siteEmail, err := sec.EncryptFor(security.PurposeSiteEmail, siteID, "owner@example.com")
	require.NoError(t, err)
	require.NoError(t, q.UpdateSiteEmail(t.Context(), controldb.UpdateSiteEmailParams{ID: siteID, EmailEnc: &siteEmail}))
	_, err = q.VerifySiteEmail(t.Context(), controldb.VerifySiteEmailParams{ID: siteID, EmailEnc: &siteEmail})
	require.NoError(t, err)
	second, err := s.controlDB.CreateSite(t.Context())
	require.NoError(t, err)
	third, err := s.controlDB.CreateSite(t.Context())
	require.NoError(t, err)
	secondID, thirdID := second.SiteDB.Subdomain, third.SiteDB.Subdomain
	// Three control admins have emails that a generation the server does not have encrypted, as one lost by mistake.
	// control_identities.email_enc is the first column a move reads, and a move reads two secrets at a time.
	lost := security.NewSecurityConfig("", consts.Test, s.config.HostName, false)
	require.NoError(t, lost.UseKeySets(testutils.KeyGenerations(t, "2026A"), security.KeySets{Primary: "2026A"}))
	lostIDs := []int64{}
	for _, name := range []string{"reader", "lost1", "lost2"} {
		_, err := s.controlDB.CreateControlIdentity(t.Context(), name, consts.ControlRoleRead, nil)
		require.NoError(t, err)
		identity, err := q.GetControlIdentity(t.Context(), controldb.GetControlIdentityParams{Name: name})
		require.NoError(t, err)
		lostIDs = append(lostIDs, identity.ID)
		email, err := lost.EncryptFor(security.PurposeControlEmail, "", name+"@example.com")
		require.NoError(t, err)
		require.NoError(t, q.UpdateControlIdentityEmail(t.Context(), controldb.UpdateControlIdentityEmailParams{ID: identity.ID, EmailEnc: &email}))
	}
	lostEmails := s.secrets(lost.PrimaryKeyPrefix())
	require.Len(t, lostEmails, 3)
	time.Sleep(2 * time.Millisecond) // a JWT issued in the millisecond its credentials were made is refused
	// The control plane has the TOTP secrets of its four admins, and the three emails. The first site has all but
	// the control admin's secret, and its email.
	inControl, inSite := int64(4), int64(len(rollSiteSecrets))
	inSecond, inThird := int64(len(s.ciphertexts(secondID))), int64(len(s.ciphertexts(thirdID)))
	require.Positive(t, inSecond)
	require.Positive(t, inThird)
	inSites := inSite + inSecond + inThird
	groups := func(keys controlmodels.Keys) []controlmodels.KeySecrets {
		return []controlmodels.KeySecrets{keys.All, keys.Control, keys.Sites}
	}

	// All that is readable is under the primary, 2027A: there is nothing to move, and a move moves nothing. The page
	// counts the secrets that no generation decrypts, and does not read each of them to name it, as the start does.
	sqltiming.SetSamplePercent(100)
	named := func() (count int64) {
		for _, query := range sqltiming.Slowest(math.MaxInt) {
			if query.DB == "controldb" && query.Query == "GetSecretsByKeyPrefix" {
				count += query.Count
			}
		}
		return count
	}
	namedBefore := named()
	keys := s.keys()
	require.Zero(t, named()-namedBefore, "the Keys page names no secret")
	sqltiming.SetSamplePercent(0)
	require.Equal(t, []int64{0, inControl + inSites, 0}, []int64{keys.Generations[0].Secrets, keys.Generations[1].Secrets, keys.Generations[2].Secrets})
	require.EqualValues(t, 3, keys.UnreadableSecrets)
	require.Equal(t, []controlmodels.KeySecrets{{Secrets: inControl + 3 + inSites, UnderPrimary: inControl + inSites},
		{Secrets: inControl + 3, UnderPrimary: inControl}, {Secrets: inSites, UnderPrimary: inSites}}, groups(keys))
	require.EqualValues(t, 100, keys.Sites.Percent())
	require.Equal(t, []int64{3, 3}, []int64{keys.SitesTotal, keys.SitesDone})
	require.Empty(t, keys.SitesToMove)
	require.Nil(t, keys.Migration)

	// 2028A is promoted: nothing is under it until a secret is saved
	s.promoted("2028A")
	s.created(admin, consts.IdentityRoleAdmin, "/settings/identities", `{"name": "papa", "role": "admin"}`)
	keys = s.keys()
	inSite, inSites = inSite+1, inSites+1
	require.Equal(t, []controlmodels.KeySecrets{{Secrets: inControl + 3 + inSites, UnderPrimary: 1}, {Secrets: inControl + 3}, {Secrets: inSites, UnderPrimary: 1}}, groups(keys))
	require.Equal(t, 100/(inControl+3+inSites), keys.All.Percent())
	require.Equal(t, []int64{3, 0}, []int64{keys.SitesTotal, keys.SitesDone})
	require.ElementsMatch(t, []controlmodels.KeySecrets{{SiteID: siteID, Secrets: inSite, UnderPrimary: 1}, {SiteID: secondID, Secrets: inSecond}, {SiteID: thirdID, Secrets: inThird}}, keys.SitesToMove)
	plaintexts := s.plaintexts()
	require.Len(t, plaintexts, int(inControl+inSites))
	status, signedIn := s.signIn(admin, s.site.AdminPassword, "123123")
	require.Equal(t, http.StatusOK, status)
	adminBefore, err := q.GetControlIdentity(t.Context(), controldb.GetControlIdentityParams{Name: admin})
	require.NoError(t, err)
	// The ciphertexts of no site and of each site, as they are before a move
	stored := map[string]map[string]string{"": s.ciphertexts(""), siteID: s.ciphertexts(siteID), secondID: s.ciphertexts(secondID), thirdID: s.ciphertexts(thirdID)}
	unchanged := func(why string, sites ...string) {
		for _, site := range sites {
			require.Equal(t, stored[site], s.ciphertexts(site), "%s: the stored secrets of %q", why, site)
		}
	}
	under2028 := func(site string) int {
		under := 0
		for where := range s.secrets(prefix2028) {
			if _, has := stored[site][where]; has {
				under++
			}
		}
		return under
	}

	// What is refused moves nothing, and starts no move
	for _, path := range []string{"/keys/migrate/control", "/keys/migrate/sites", "/keys/migrate/sites/" + secondID} {
		refused := func(why string, role consts.ControlRole, name string, want int, message string) {
			status, body := s.control(role, name, http.MethodPost, path)
			require.Equal(t, want, status, "%s: %s: %s", why, path, body)
			require.Contains(t, body, message, why)
			time.Sleep(20 * time.Millisecond)
			unchanged(why+" "+path, "", siteID, secondID, thirdID)
			require.Empty(t, s.migratedEvents(), why)
		}
		refused("a read only admin", consts.ControlRoleRead, "reader", http.StatusForbidden, "")
		require.Nil(t, s.controlDB.KeyMigration.Load())
		s.controlDB.KeyMigration.Store(&security.KeyMigration{To: "2028A", Running: true})
		refused("a move while one runs", consts.ControlRoleAdmin, admin, http.StatusBadRequest, "the stored secrets are already being moved to the primary generation")
		s.controlDB.KeyMigration.Store(nil)
	}

	// A site that is not there is not found, and starts no move
	status, body := s.control(consts.ControlRoleAdmin, admin, http.MethodPost, "/keys/migrate/sites/nosuchsi")
	require.Equal(t, http.StatusNotFound, status, body)
	require.Nil(t, s.controlDB.KeyMigration.Load())

	// Migrate on one site moves that site's secrets, and no other
	require.Equal(t, security.KeyMigration{By: admin, Scope: "site", Site: secondID, From: "2027A", To: "2028A", Moved: int(inSecond), Sites: 1, SitesDone: 1},
		s.migrate("/keys/migrate/sites/"+secondID))
	unchanged("one site moved", "", siteID, thirdID)
	require.EqualValues(t, inSecond, under2028(secondID))
	keys = s.keys()
	require.Equal(t, []int64{3, 1}, []int64{keys.SitesTotal, keys.SitesDone})
	require.ElementsMatch(t, []controlmodels.KeySecrets{{SiteID: siteID, Secrets: inSite, UnderPrimary: 1}, {SiteID: thirdID, Secrets: inThird}}, keys.SitesToMove)
	require.Equal(t, controlmodels.KeySecrets{Secrets: inSites, UnderPrimary: 1 + inSecond}, keys.Sites)
	require.Zero(t, keys.Control.UnderPrimary)
	events := s.migratedEvents()
	require.Len(t, events, 1)
	require.JSONEq(t, fmt.Sprintf(`{"by": "admin", "scope": "site", "site": %q, "from": "2027A", "to": "2028A", "moved": %d, "sites": 1, "sites_done": 1}`, secondID, inSecond), events[0])
	stored[secondID] = s.ciphertexts(secondID)

	// Migrate all sites moves the secrets of the two other sites, and none of the control plane
	require.Equal(t, security.KeyMigration{By: admin, Scope: "sites", From: "2027A", To: "2028A", Moved: int(inSite - 1 + inThird), Sites: 2, SitesDone: 2},
		s.migrate("/keys/migrate/sites"))
	unchanged("all sites moved", "", secondID)
	keys = s.keys()
	require.Equal(t, []int64{3, 3}, []int64{keys.SitesTotal, keys.SitesDone})
	require.Empty(t, keys.SitesToMove)
	require.Equal(t, []controlmodels.KeySecrets{{Secrets: inControl + 3 + inSites, UnderPrimary: inSites}, {Secrets: inControl + 3}, {Secrets: inSites, UnderPrimary: inSites}}, groups(keys))
	require.EqualValues(t, 100, keys.Sites.Percent())
	require.Len(t, s.secrets(prefix2027), int(inControl), "the control plane's secrets are still under 2027A")
	stored[siteID], stored[thirdID] = s.ciphertexts(siteID), s.ciphertexts(thirdID)

	// Migrate control moves the secrets of no site that are read, past the three that are not, and none of a site
	require.Equal(t, security.KeyMigration{By: admin, Scope: "control", From: "2027A", To: "2028A", Moved: int(inControl), Sites: 1, SitesDone: 1},
		s.migrate("/keys/migrate/control"))
	unchanged("the control plane moved", siteID, secondID, thirdID)
	keys = s.keys()
	require.Equal(t, []int64{0, 0, inControl + inSites}, []int64{keys.Generations[0].Secrets, keys.Generations[1].Secrets, keys.Generations[2].Secrets})
	require.Equal(t, []controlmodels.KeySecrets{{Secrets: inControl + 3 + inSites, UnderPrimary: inControl + inSites},
		{Secrets: inControl + 3, UnderPrimary: inControl}, {Secrets: inSites, UnderPrimary: inSites}}, groups(keys))
	require.Equal(t, inControl*100/(inControl+3), keys.Control.Percent())
	require.EqualValues(t, 3, keys.UnreadableSecrets)
	require.Empty(t, s.secrets(prefix2027))
	require.Equal(t, lostEmails, s.secrets(lost.PrimaryKeyPrefix()), "a secret that no generation decrypts is not changed")
	require.Equal(t, plaintexts, s.plaintexts(), "each secret decrypts to what it was")
	require.Len(t, s.migratedEvents(), 3)

	// Only the ciphertexts changed
	s.works("the stored secrets moved to 2028A")
	require.Equal(t, http.StatusOK, s.status(http.MethodGet, "http://"+siteID+".localhost/settings/account", "", "Authorization", "Bearer "+signedIn), "no one is signed out")
	row, err := q.GetSite(t.Context(), controldb.GetSiteParams{ID: siteID})
	require.NoError(t, err)
	require.NotEqual(t, siteEmail, *row.EmailEnc)
	require.NotNil(t, row.EmailVerifiedAt, "the site's email is still verified")
	adminNow, err := q.GetControlIdentity(t.Context(), controldb.GetControlIdentityParams{Name: admin})
	require.NoError(t, err)
	require.NotEqual(t, adminBefore.TotpSecretEnc, adminNow.TotpSecretEnc)
	require.Equal(t, adminBefore.CredentialsChangedAt, adminNow.CredentialsChangedAt)
	record, _ := s.record()
	require.Equal(t, `{"primary":"2028A"}`, record, "a move does not change the record")

	// A second move of each moves nothing
	stored = map[string]map[string]string{"": s.ciphertexts(""), siteID: s.ciphertexts(siteID), secondID: s.ciphertexts(secondID), thirdID: s.ciphertexts(thirdID)}
	for _, path := range []string{"/keys/migrate/control", "/keys/migrate/sites", "/keys/migrate/sites/" + secondID} {
		migration := s.migrate(path)
		require.Zero(t, migration.Moved, path)
		require.False(t, migration.Stopped, path)
		unchanged("a second move "+path, "", siteID, secondID, thirdID)
	}
	require.Len(t, s.migratedEvents(), 6)

	// With no secret that is not read, all are under the primary
	for _, id := range lostIDs {
		require.NoError(t, q.UpdateControlIdentityEmail(t.Context(), controldb.UpdateControlIdentityEmailParams{ID: id}))
	}
	keys = s.keys()
	require.EqualValues(t, 100, keys.All.Percent())
	require.EqualValues(t, 100, keys.Control.Percent())
	require.Zero(t, keys.UnreadableSecrets)

	// 2027A is lost by mistake: 2028A reads every stored secret
	s.useKeySets("2028A")
	s.backupsNotRead()
	require.Equal(t, plaintexts, s.plaintexts())
	s.works("2027A lost after the move")
}

// A promote during a move of stored secrets stops the move: it moves nothing more, and each secret is read, some
// under each generation. A new move takes them to the new primary.
func TestPromoteDuringMigrateSecrets(t *testing.T) {
	s := recorded2027A(t)
	prefix2028 := s.generations[2].EncryptionKeyPrefixes()[0]
	plaintexts := s.plaintexts()
	require.Len(t, plaintexts, len(rollSiteSecrets))
	s.promoted("2028A")
	// A move waits a second after each two secrets
	db.KeyMigratePause = time.Second
	t.Cleanup(func() { db.KeyMigratePause = time.Millisecond })
	status, body := s.control(consts.ControlRoleAdmin, consts.FIRST_ADMIN_NAME, http.MethodPost, "/keys/migrate/sites")
	require.Equal(t, http.StatusOK, status, body)
	require.Eventually(t, func() bool { return s.keys().Migration.Moved > 0 }, 10*time.Second, 5*time.Millisecond)

	// 2027A is promoted again while it waits
	s.promoted("2027A")
	require.True(t, s.keys().Migration.Running)
	require.Eventually(t, func() bool { return !s.keys().Migration.Running }, 10*time.Second, 5*time.Millisecond)
	require.Equal(t, security.KeyMigration{By: consts.FIRST_ADMIN_NAME, Scope: "sites", From: "2027A", To: "2028A", Moved: 2, Sites: 1, Stopped: true}, *s.keys().Migration)
	require.Len(t, s.secrets(prefix2028), 2, "the move stopped after its first two secrets")
	require.Equal(t, plaintexts, s.plaintexts())
	s.works("a promote during a move")
	require.JSONEq(t, `{"by": "admin", "scope": "sites", "from": "2027A", "to": "2028A", "moved": 2, "sites": 1, "sites_done": 0, "stopped": true}`, s.migratedEvents()[0])

	// A new move takes the two to 2027A, the primary now
	db.KeyMigratePause = time.Millisecond
	moved, unreadable, err := s.migrated()
	require.NoError(t, err)
	require.Empty(t, unreadable)
	require.Equal(t, 2, moved)
	require.Empty(t, s.secrets(prefix2028))
	require.EqualValues(t, 100, s.keys().All.Percent())
	require.Equal(t, plaintexts, s.plaintexts())
	s.works("the secrets moved to 2027A again")
}
