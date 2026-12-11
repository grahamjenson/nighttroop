package db_test

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/sqltiming"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/security"
	"nighttroop.t1d.nz/utils/testutils"
)

// Every column of the control DB that holds a ciphertext, named with _enc, is one a key roll moves to the new key: a
// new one not added to storedSecrets would stay under the old key, and be lost if that key is lost by mistake
func TestEveryEncryptedColumnIsMovedByAKeyRoll(t *testing.T) {
	schema, err := os.ReadFile("../sql/controldb/schema_gen.sql")
	require.NoError(t, err)
	columns := []string{}
	table := ""
	for _, line := range regexp.MustCompile(`(?m)^CREATE TABLE (\w+)|^\s+(\w+_enc) `).FindAllStringSubmatch(string(schema), -1) {
		if line[1] != "" {
			table = line[1]
		} else {
			columns = append(columns, table+"."+line[2])
		}
	}
	slices.Sort(columns)
	require.Len(t, columns, 8)
	require.Equal(t, columns, db.StoredSecretKinds())
	// and one that the start checks, and counts for each generation
	queries, err := os.ReadFile("../sql/controldb/queries/key_roll.sql")
	require.NoError(t, err)
	for _, column := range columns {
		require.Equal(t, 3, strings.Count(string(queries), "'"+column+"'"), "CountSecretsByKeyPrefix, GetSecretsByKeyPrefix and GetSecretSitesByKeyPrefix read %s", column)
	}
}

// A key roll moves the emails of a site and of a control admin to the new primary generation's key, and changes
// nothing else of a row: a verified email stays verified, and no identity is signed out, as one whose credentials
// changed is
func TestMigrateSecretsChangesOnlyTheCiphertext(t *testing.T) {
	cfg := *testutils.GetTestServerConfig()
	cfg.Security = security.NewSecurityConfig("", consts.Test, cfg.HostName, false)
	controlDB, err := db.NewControlDB(t.Context(), &cfg)
	require.NoError(t, err)
	// The secrets are first encrypted with the generation 2027A, then moved to 2028A
	generations := testutils.KeyGenerations(t, "2027A", "2028A")
	require.NoError(t, cfg.Security.UseKeySets(generations[:2], security.KeySets{Primary: "2027A"}))
	require.NoError(t, controlDB.SeedDevAdmin(t.Context()))
	site, err := controlDB.CreateSite(t.Context())
	require.NoError(t, err)
	q, sec, siteID := controlDB.Queries, cfg.Security, site.SiteDB.Subdomain
	admin, err := q.GetControlIdentity(t.Context(), controldb.GetControlIdentityParams{Name: consts.FIRST_ADMIN_NAME})
	require.NoError(t, err)

	siteEmail, err := sec.EncryptFor(security.PurposeSiteEmail, siteID, "owner@example.com")
	require.NoError(t, err)
	require.NoError(t, q.UpdateSiteEmail(t.Context(), controldb.UpdateSiteEmailParams{ID: siteID, EmailEnc: &siteEmail}))
	verified, err := q.VerifySiteEmail(t.Context(), controldb.VerifySiteEmailParams{ID: siteID, EmailEnc: &siteEmail})
	require.NoError(t, err)
	require.EqualValues(t, 1, verified)
	adminEmail, err := sec.EncryptFor(security.PurposeControlEmail, "", "admin@example.com")
	require.NoError(t, err)
	require.NoError(t, q.UpdateControlIdentityEmail(t.Context(), controldb.UpdateControlIdentityEmailParams{ID: admin.ID, EmailEnc: &adminEmail}))
	identity, err := q.GetSiteIdentity(t.Context(), controldb.GetSiteIdentityParams{SiteID: siteID, Name: consts.FIRST_ADMIN_NAME})
	require.NoError(t, err)

	// A secret saved since it was read is kept: the row takes the new ciphertext only while it holds the one read
	kept, err := q.MoveSiteIdentityTOTP(t.Context(), controldb.MoveSiteIdentityTOTPParams{New: "new", ID: identity.ID, Old: "not what it holds"})
	require.NoError(t, err)
	require.Zero(t, kept)

	require.NoError(t, sec.UseKeySets(generations, security.KeySets{Primary: "2028A"}))
	// A promote moves nothing: each secret is counted with the generation that encrypted it
	counts, lost, err := controlDB.StoredSecretsByGeneration(t.Context())
	require.NoError(t, err)
	require.Empty(t, lost)
	require.Equal(t, map[string]int64{"2027A": 4}, counts)
	// Without 2027A the four are counted with no generation, and named
	require.NoError(t, sec.UseKeySets([]*security.Generation{generations[0], generations[2]}, security.KeySets{Primary: "2028A"}))
	counts, lost, err = controlDB.StoredSecretsByGeneration(t.Context())
	require.NoError(t, err)
	require.Equal(t, map[string]int64{"": 4}, counts)
	require.Equal(t, []string{
		fmt.Sprintf(`control_identities.email_enc (site "", row %d, connector "")`, admin.ID),
		fmt.Sprintf(`control_identities.totp_secret_enc (site "", row %d, connector "")`, admin.ID),
		fmt.Sprintf(`site_identities.totp_secret_enc (site %q, row %d, connector "")`, siteID, identity.ID),
		fmt.Sprintf(`sites.email_enc (site %q, row 0, connector "")`, siteID),
	}, lost)

	require.NoError(t, sec.UseKeySets(generations, security.KeySets{Primary: "2028A"}))
	// The secrets of no site, then those of the sites: the emails and the TOTP secrets of the control admin and of the site
	db.KeyMigratePause = time.Millisecond
	t.Cleanup(func() { db.KeyMigratePause = time.Second })
	for _, scope := range []string{db.MigrateControl, db.MigrateSites} {
		require.NoError(t, controlDB.MigrateSecrets(t.Context(), "admin", scope, ""))
		require.Eventually(t, func() bool { return !controlDB.KeyMigration.Load().Running }, 20*time.Second, time.Millisecond)
		require.Equal(t, security.KeyMigration{By: "admin", Scope: scope, From: "2027A", To: "2028A", Moved: 2, Sites: 1, SitesDone: 1}, *controlDB.KeyMigration.Load())
	}
	counts, _, err = controlDB.StoredSecretsByGeneration(t.Context())
	require.NoError(t, err)
	require.Equal(t, map[string]int64{"2028A": 4}, counts)
	// Without 2027A, so what is read below is encrypted with 2028A
	require.NoError(t, sec.UseKeySets([]*security.Generation{generations[0], generations[2]}, security.KeySets{Primary: "2028A"}))

	row, err := q.GetSite(t.Context(), controldb.GetSiteParams{ID: siteID})
	require.NoError(t, err)
	require.NotEqual(t, siteEmail, *row.EmailEnc)
	email, err := sec.DecryptFor(security.PurposeSiteEmail, siteID, *row.EmailEnc)
	require.NoError(t, err)
	require.Equal(t, "owner@example.com", email)
	require.NotNil(t, row.EmailVerifiedAt, "the site's email is still verified")

	adminNow, err := q.GetControlIdentity(t.Context(), controldb.GetControlIdentityParams{Name: consts.FIRST_ADMIN_NAME})
	require.NoError(t, err)
	email, err = sec.DecryptFor(security.PurposeControlEmail, "", *adminNow.EmailEnc)
	require.NoError(t, err)
	require.Equal(t, "admin@example.com", email)
	require.Equal(t, admin.CredentialsChangedAt, adminNow.CredentialsChangedAt, "the control admin is not signed out")
	identityNow, err := q.GetSiteIdentity(t.Context(), controldb.GetSiteIdentityParams{SiteID: siteID, Name: consts.FIRST_ADMIN_NAME})
	require.NoError(t, err)
	require.NotEqual(t, identity.TotpSecretEnc, identityNow.TotpSecretEnc)
	require.Equal(t, identity.CredentialsChangedAt, identityNow.CredentialsChangedAt, "the site's admin is not signed out")
}

// A move says the generations that the secrets of its own scope are under, not those of every secret: a move of the
// control plane's secrets that are all under the primary names none, while a site still has secrets under the one
// before. Only the start names the secrets that no generation decrypts, which reads each of them: a move and the
// count of the Keys page do not.
func TestMigrateSecretsReadsOnlyItsScope(t *testing.T) {
	cfg := *testutils.GetTestServerConfig()
	cfg.Security = security.NewSecurityConfig("", consts.Test, cfg.HostName, false)
	controlDB, err := db.NewControlDB(t.Context(), &cfg)
	require.NoError(t, err)
	generations := testutils.KeyGenerations(t, "2027A", "2028A")
	require.NoError(t, cfg.Security.UseKeySets(generations[:2], security.KeySets{Primary: "2027A"}))
	require.NoError(t, controlDB.SeedDevAdmin(t.Context()))
	site, err := controlDB.CreateSite(t.Context())
	require.NoError(t, err)
	q, siteID := controlDB.Queries, site.SiteDB.Subdomain
	// The control admin's email is under a generation that the server does not have, as one lost by mistake
	lost := security.NewSecurityConfig("", consts.Test, cfg.HostName, false)
	require.NoError(t, lost.UseKeySets(testutils.KeyGenerations(t, "2026A"), security.KeySets{Primary: "2026A"}))
	admin, err := q.GetControlIdentity(t.Context(), controldb.GetControlIdentityParams{Name: consts.FIRST_ADMIN_NAME})
	require.NoError(t, err)
	email, err := lost.EncryptFor(security.PurposeControlEmail, "", "admin@example.com")
	require.NoError(t, err)
	require.NoError(t, q.UpdateControlIdentityEmail(t.Context(), controldb.UpdateControlIdentityEmailParams{ID: admin.ID, EmailEnc: &email}))
	require.NoError(t, cfg.Security.UseKeySets(generations, security.KeySets{Primary: "2028A"}))

	sqltiming.SetSamplePercent(100)
	t.Cleanup(func() { sqltiming.SetSamplePercent(0) })
	// reads is how many times the query that reads each stored secret has run
	reads := func() (count int64) {
		for _, query := range sqltiming.Slowest(1 << 30) {
			if query.DB == "controldb" && query.Query == "GetSecretsByKeyPrefix" {
				count += query.Count
			}
		}
		return count
	}
	db.KeyMigratePause = time.Millisecond
	t.Cleanup(func() { db.KeyMigratePause = time.Second })
	migrate := func(scope, site string) security.KeyMigration {
		require.NoError(t, controlDB.MigrateSecrets(t.Context(), "admin", scope, site))
		require.Eventually(t, func() bool { return !controlDB.KeyMigration.Load().Running }, 20*time.Second, time.Millisecond)
		return *controlDB.KeyMigration.Load()
	}

	// The control plane: its TOTP secret is moved. The move reads the two secrets, then the one it left: it does not
	// also read the secrets that no generation decrypts to name them.
	before := reads()
	require.Equal(t, security.KeyMigration{By: "admin", Scope: db.MigrateControl, From: "2027A", To: "2028A", Moved: 1, Sites: 1, SitesDone: 1}, migrate(db.MigrateControl, ""))
	require.EqualValues(t, 2, reads()-before)
	// Again: the control plane has no secret under 2027A now, and the site's secret is not its own
	require.Equal(t, security.KeyMigration{By: "admin", Scope: db.MigrateControl, To: "2028A", Sites: 1, SitesDone: 1}, migrate(db.MigrateControl, ""))

	// Each scope counts its own
	before = reads()
	for of, want := range map[*controldb.CountSecretsByKeyPrefixParams]map[string]int64{
		{}:                {"": 1, "2027A": 1, "2028A": 1},
		{SiteID: new("")}: {"": 1, "2028A": 1},
		{SiteID: &siteID}: {"2027A": 1},
		{Sites: true}:     {"2027A": 1},
	} {
		counts, lostPrefixes, err := controlDB.CountStoredSecrets(t.Context(), *of)
		require.NoError(t, err)
		require.Equal(t, want, counts)
		require.Len(t, lostPrefixes, int(want[""]))
	}
	require.Zero(t, reads()-before, "a count names no secret")
	// The start counts the same, and names the lost one
	counts, unreadable, err := controlDB.StoredSecretsByGeneration(t.Context())
	require.NoError(t, err)
	require.Equal(t, map[string]int64{"": 1, "2027A": 1, "2028A": 1}, counts)
	require.Equal(t, []string{fmt.Sprintf(`control_identities.email_enc (site "", row %d, connector "")`, admin.ID)}, unreadable)
	require.EqualValues(t, 1, reads()-before)

	// The one site, then the sites: the first names 2027A, and then no site has a secret under it
	require.Equal(t, security.KeyMigration{By: "admin", Scope: db.MigrateSite, Site: siteID, From: "2027A", To: "2028A", Moved: 1, Sites: 1, SitesDone: 1}, migrate(db.MigrateSite, siteID))
	require.Equal(t, security.KeyMigration{By: "admin", Scope: db.MigrateSites, To: "2028A"}, migrate(db.MigrateSites, ""))
}
