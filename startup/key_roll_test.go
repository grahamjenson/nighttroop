package startup

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/page"
	"nighttroop.t1d.nz/utils/s3utils"
	"nighttroop.t1d.nz/utils/security"
	"nighttroop.t1d.nz/utils/testutils"
)

// A start moves no stored secret. After a promote the secrets stay with the generation that encrypted them: the start
// logs how many each generation has, and pages no one. A start without the generation that encrypted them pages the
// admin, naming each secret it cannot read, and still starts.
func TestStartChecksStoredSecretsAndMovesNone(t *testing.T) {
	cfg := *testutils.GetTestServerConfig()
	cfg.Security = security.NewSecurityConfig("", consts.Test, cfg.HostName, false)
	generations := testutils.KeyGenerations(t, "2027A", "2028A")
	with2027, with2028 := generations[:2], []*security.Generation{generations[0], generations[2]}
	controlDB, err := db.NewControlDB(t.Context(), &cfg)
	require.NoError(t, err)
	require.NoError(t, cfg.Security.UseKeySets(with2027, security.KeySets{Primary: "2027A"}))
	require.NoError(t, controlDB.SeedDevAdmin(t.Context()))
	stored := func() string {
		admin, err := controlDB.Queries.GetControlIdentity(t.Context(), controldb.GetControlIdentityParams{Name: consts.FIRST_ADMIN_NAME})
		require.NoError(t, err)
		return admin.TotpSecretEnc
	}
	secret := stored()
	var logs bytes.Buffer
	testutils.UseLogHandler(t, slog.NewTextHandler(&logs, nil))
	pages := []string{}
	admin := func(_ context.Context, level page.Level, message string, args ...any) {
		pages = append(pages, fmt.Sprint(level, message, args))
	}
	promoted := security.KeySets{Primary: "2028A"}

	// 2028A was promoted: a start leaves the secret with 2027A
	require.NoError(t, cfg.Security.UseKeySets(generations, promoted))
	checkStoredSecrets(t.Context(), controlDB, admin)
	require.Contains(t, logs.String(), `msg="A generation of keys decrypts each stored secret" secrets=map[2027A:1]`)
	require.Equal(t, secret, stored(), "a start moves no secret to the primary generation")
	require.Empty(t, pages)

	// KEY_SET_2027A was lost by mistake while it still has a secret
	logs.Reset()
	require.NoError(t, cfg.Security.UseKeySets(with2028, promoted))
	checkStoredSecrets(t.Context(), controlDB, admin)
	require.Len(t, pages, 1)
	require.Contains(t, pages[0], "No generation of keys decrypts some stored secrets: set again the KEY_SET_<NAME> that has their key")
	require.Contains(t, pages[0], `[unreadable 1 secrets [control_identities.totp_secret_enc (site "", row 1, connector "")]`)
	require.NotContains(t, logs.String(), "A generation of keys decrypts each stored secret")
	require.Equal(t, secret, stored(), "a secret that cannot be read is left as it is")

	// With it back the start pages no one
	require.NoError(t, cfg.Security.UseKeySets(generations, promoted))
	checkStoredSecrets(t.Context(), controlDB, admin)
	require.Contains(t, logs.String(), `secrets=map[2027A:1]`)
	require.Len(t, pages, 1)
}

// A server whose control DB records a primary generation of keys that is not in its environment does not start, and
// says which KEY_SET_<NAME> is missing: it would encrypt with another key. With the generation back, it starts. A
// start after a promote uses the promoted generation, and moves no secret.
func TestStartRefusesAMissingPrimaryGeneration(t *testing.T) {
	cfg := productionConfig(t)
	cfg.Security = security.NewSecurityConfig("", consts.Test, cfg.HostName, false)
	generations := testutils.KeyGenerations(t, "2027A")
	noPage := func(_ context.Context, _ page.Level, message string, _ ...any) { t.Fatalf("paged: %s", message) }
	open := func() (*db.ControlDB, error) {
		return openControlDB(t.Context(), cfg, s3utils.NewS3Client(cfg), nil, noPage, &startSteps{})
	}

	// KEY_SET_2027A is added: the server starts, and KEY_SETS is still the primary
	require.NoError(t, cfg.Security.UseKeySets(generations, security.KeySets{}))
	prefix := cfg.Security.PrimaryKeyPrefix()
	controlDB, err := open()
	require.NoError(t, err)
	require.Equal(t, prefix, cfg.Security.PrimaryKeyPrefix())
	// A control admin promotes it, which the control DB records, and the server uses it at once
	require.NoError(t, controlDB.SeedDevAdmin(t.Context()))
	stored := func() string {
		admin, err := controlDB.Queries.GetControlIdentity(t.Context(), controldb.GetControlIdentityParams{Name: consts.FIRST_ADMIN_NAME})
		require.NoError(t, err)
		return admin.TotpSecretEnc
	}
	secret := stored()
	require.True(t, strings.HasPrefix(secret, prefix))
	was, err := controlDB.PromoteKeySet(t.Context(), "2027A", consts.FIRST_ADMIN_NAME)
	require.NoError(t, err)
	require.Equal(t, security.FirstGeneration, was)
	promoted := cfg.Security.PrimaryKeyPrefix()
	require.NotEqual(t, prefix, promoted)
	require.NoError(t, controlDB.Close())

	// A restart after the promote: the recorded primary encrypts, no secret is moved to it, and no one is paged
	require.NoError(t, cfg.Security.UseKeySets(generations, security.KeySets{}))
	controlDB, err = open()
	require.NoError(t, err)
	require.Equal(t, promoted, cfg.Security.PrimaryKeyPrefix())
	require.Equal(t, secret, stored(), "a start moves no secret to the primary generation")
	require.NoError(t, controlDB.Close())

	require.NoError(t, cfg.Security.UseKeySets(generations[:1], security.KeySets{}))
	_, err = open()
	require.ErrorContains(t, err, "the control DB records 2027A as the primary generation of keys, and KEY_SET_2027A is not set")
	require.Equal(t, prefix, cfg.Security.PrimaryKeyPrefix())

	require.NoError(t, cfg.Security.UseKeySets(generations, security.KeySets{}))
	controlDB, err = open()
	require.NoError(t, err)
	t.Cleanup(func() { controlDB.Close() })
	require.NotEqual(t, prefix, cfg.Security.PrimaryKeyPrefix(), "the recorded primary encrypts")
}
