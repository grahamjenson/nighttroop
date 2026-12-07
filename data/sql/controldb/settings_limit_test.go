package controldb_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/settings"
	"nighttroop.t1d.nz/utils/testutils"
)

// A site's and an identity's settings are stored, and read back, up to settings.MaxJSONBytes, which is what their
// columns take: settings over 4096 bytes, the limit before, and those at the limit. One byte more is not stored, and
// is read as no settings.
func TestSettingsAreStoredUpToTheirLimit(t *testing.T) {
	_, control, site := testutils.NewControlDBWithSite(t)
	q, ctx, siteID := control.Queries, t.Context(), site.SiteDB.Subdomain
	identity, err := q.GetSiteIdentity(ctx, controldb.GetSiteIdentityParams{SiteID: siteID, Name: consts.FIRST_ADMIN_NAME})
	require.NoError(t, err)
	for _, table := range []string{"sites", "site_identities"} {
		limit, ok := controldb.ColumnLimitOf(table, "SettingsJson")
		require.True(t, ok, table)
		require.Equal(t, settings.MaxJSONBytes, limit.MaxLength, table)
	}
	// Settings of a number of bytes: a time zone, and a setting of a later version, which is not read
	of := func(bytes int) string {
		stored := `{"version":1,"timezone":"Pacific/Auckland","later":""}`
		return strings.Replace(stored, `""`, `"`+strings.Repeat("x", bytes-len(stored))+`"`, 1)
	}
	for _, bytes := range []int{5000, settings.MaxJSONBytes} {
		stored := of(bytes)
		require.Len(t, stored, bytes)
		require.NoError(t, q.UpdateSiteSettings(ctx, controldb.UpdateSiteSettingsParams{ID: siteID, SettingsJson: stored}))
		require.NoError(t, q.UpdateSiteIdentitySettings(ctx, controldb.UpdateSiteIdentitySettingsParams{ID: identity.ID, SiteID: siteID, SettingsJson: stored}))
		siteRow, err := q.GetSite(ctx, controldb.GetSiteParams{ID: siteID})
		require.NoError(t, err)
		identityRow, err := q.GetSiteIdentity(ctx, controldb.GetSiteIdentityParams{SiteID: siteID, Name: consts.FIRST_ADMIN_NAME})
		require.NoError(t, err)
		for _, row := range []string{siteRow.SettingsJson, identityRow.SettingsJson} {
			require.Equal(t, stored, row)
			require.Equal(t, "Pacific/Auckland", *settings.SettingsFromJSON(row).Timezone, bytes)
		}
	}
	over := of(settings.MaxJSONBytes + 1)
	require.Error(t, q.UpdateSiteSettings(ctx, controldb.UpdateSiteSettingsParams{ID: siteID, SettingsJson: over}))
	require.Error(t, q.UpdateSiteIdentitySettings(ctx, controldb.UpdateSiteIdentitySettingsParams{ID: identity.ID, SiteID: siteID, SettingsJson: over}))
	require.Nil(t, settings.SettingsFromJSON(over).Timezone)
}
