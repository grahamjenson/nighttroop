package startup

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/page"
	"nighttroop.t1d.nz/utils/security"
	"nighttroop.t1d.nz/utils/testutils"
)

// A start with a rolled KEY_SETS encrypts the stored secrets again and logs how many, paging no one. A start with
// KEY_SETS that has lost their key pages the admin, naming each secret it cannot read, and still starts.
func TestStartReEncryptsStoredSecrets(t *testing.T) {
	cfg := *testutils.GetTestServerConfig()
	cfg.Security = security.NewSecurityConfig("", consts.Test, cfg.HostName, false)
	controlDB, err := db.NewControlDB(t.Context(), &cfg)
	require.NoError(t, err)
	require.NoError(t, controlDB.SeedDevAdmin(t.Context()))
	var logs bytes.Buffer
	testutils.UseLogHandler(t, slog.NewTextHandler(&logs, nil))
	pages := []string{}
	admin := func(_ context.Context, level page.Level, message string, args ...any) {
		pages = append(pages, fmt.Sprint(level, message, args))
	}

	both, err := security.RollKeySets(security.DevKeySets)
	require.NoError(t, err)
	newOnly, err := security.DropOldKeySets(both)
	require.NoError(t, err)

	// The old keys were removed before any start with both
	require.NoError(t, cfg.Security.ConfigCreateEncryptionKeys(newOnly))
	reEncryptSecrets(t.Context(), controlDB, admin)
	require.Len(t, pages, 1)
	require.Contains(t, pages[0], "KEY_SETS cannot decrypt stored secrets: put back the KEY_SETS that has their key")
	require.Contains(t, pages[0], `control_identities.totp_secret_enc (site "", row 1, connector "")`)
	require.NotContains(t, logs.String(), "Stored secrets are all encrypted")

	// With the old keys back the start moves them, and the old keys can then be removed
	require.NoError(t, cfg.Security.ConfigCreateEncryptionKeys(both))
	reEncryptSecrets(t.Context(), controlDB, admin)
	require.Contains(t, logs.String(), `msg="Stored secrets are all encrypted with the primary key of KEY_SETS" re-encrypted=1`)
	require.NoError(t, cfg.Security.ConfigCreateEncryptionKeys(newOnly))
	reEncryptSecrets(t.Context(), controlDB, admin)
	require.Contains(t, logs.String(), `msg="Stored secrets are all encrypted with the primary key of KEY_SETS" re-encrypted=0`)
	require.Len(t, pages, 1)
}
