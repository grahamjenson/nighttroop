package db_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/alarmsdb"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/testutils"
)

// A backup key works once, and gives the site an admin that can sign in, even when its admin was disabled or deleted
func TestRecoverSiteAdmin(t *testing.T) {
	_, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, siteID, q := context.Background(), site.SiteDB.Subdomain, controlDB.Queries
	admin := func() *controldb.SiteIdentity {
		identity, err := q.GetSiteIdentity(ctx, controldb.GetSiteIdentityParams{SiteID: siteID, Name: consts.FIRST_ADMIN_NAME})
		require.NoError(t, err)
		return identity
	}

	_, err := controlDB.RecoverSiteAdmin(ctx, siteID, siteID+":notthekey123")
	require.ErrorIs(t, err, db.ErrBadBackupKey)

	// A disabled admin is turned back on, with a new password hash, and its passkeys removed
	before := admin()
	require.NoError(t, q.CreateSiteIdentityPasskey(ctx, controldb.CreateSiteIdentityPasskeyParams{SiteID: siteID, IdentityID: before.ID, CredentialID: "lost", CredentialJson: "{}"}))
	require.NoError(t, q.UpdateSiteIdentityEnabled(ctx, controldb.UpdateSiteIdentityEnabledParams{Enabled: false, SiteID: siteID, ID: before.ID}))
	recovered, err := controlDB.RecoverSiteAdmin(ctx, siteID, site.BackupPassword)
	require.NoError(t, err)
	require.True(t, admin().Enabled)
	require.NotEqual(t, before.PasswordHash, admin().PasswordHash)
	passkeys, err := q.ListSiteIdentityPasskeys(ctx, controldb.ListSiteIdentityPasskeysParams{SiteID: siteID, IdentityID: before.ID})
	require.NoError(t, err)
	require.Empty(t, passkeys)

	// An admin another made, which could take the site back, is turned off; an identity that is not an admin is not
	_, err = controlDB.CreateSiteIdentity(ctx, q, siteID, "other", consts.IdentityRoleAdmin, nil)
	require.NoError(t, err)
	_, err = controlDB.CreateSiteIdentity(ctx, q, siteID, "user", consts.IdentityRoleUser, nil)
	require.NoError(t, err)
	recovered, err = controlDB.RecoverSiteAdmin(ctx, siteID, recovered.BackupKey)
	require.NoError(t, err)
	identity, err := q.GetSiteIdentity(ctx, controldb.GetSiteIdentityParams{SiteID: siteID, Name: "other"})
	require.NoError(t, err)
	require.False(t, identity.Enabled)
	identity, err = q.GetSiteIdentity(ctx, controldb.GetSiteIdentityParams{SiteID: siteID, Name: "user"})
	require.NoError(t, err)
	require.True(t, identity.Enabled)
	require.True(t, admin().Enabled)

	// The key it used works no more, and the one it gave works in its place, making a deleted admin again
	_, err = controlDB.RecoverSiteAdmin(ctx, siteID, site.BackupPassword)
	require.ErrorIs(t, err, db.ErrBadBackupKey)
	require.NoError(t, q.DeleteSiteIdentity(ctx, controldb.DeleteSiteIdentityParams{SiteID: siteID, ID: admin().ID}))
	again, err := controlDB.RecoverSiteAdmin(ctx, siteID, recovered.BackupKey)
	require.NoError(t, err)
	require.Equal(t, string(consts.IdentityRoleAdmin), string(admin().Role))
	require.NotEqual(t, recovered.BackupKey, again.BackupKey)

	// Whoever deleted the admin cannot block the recovery with an identity of its name that is not an admin
	require.NoError(t, q.DeleteSiteIdentity(ctx, controldb.DeleteSiteIdentityParams{SiteID: siteID, ID: admin().ID}))
	_, err = controlDB.CreateSiteIdentity(ctx, q, siteID, consts.FIRST_ADMIN_NAME, consts.IdentityRoleUserReadOnly, nil)
	require.NoError(t, err)
	impostor := admin()
	require.NoError(t, controlDB.WriteAlarms(ctx, func(aq *alarmsdb.Queries) error {
		_, err := db.SnoozeAlarms(ctx, aq, siteID, impostor.ID, []alarms.Type{alarms.UrgentLow}, 0, 1000, alarms.BySite)
		return err
	}))
	_, err = controlDB.RecoverSiteAdmin(ctx, siteID, again.BackupKey)
	require.NoError(t, err)
	require.Equal(t, string(consts.IdentityRoleAdmin), string(admin().Role))
	// The identity removed has its alarms, snoozes and their transitions removed too
	snoozes, err := controlDB.Alarms.Queries.IdentitySnoozes(ctx, alarmsdb.IdentitySnoozesParams{SiteID: siteID, IdentityID: impostor.ID})
	require.NoError(t, err)
	require.Empty(t, snoozes)
	transitions, err := db.SnoozeTransitions(ctx, controlDB.Alarms.Queries, siteID, 0, 2000, &impostor.ID, 10)
	require.NoError(t, err)
	require.Empty(t, transitions)
	identity, err = q.GetSiteIdentity(ctx, controldb.GetSiteIdentityParams{SiteID: siteID, Name: "other"})
	require.NoError(t, err)
	require.False(t, identity.Enabled, "the other admin stays off")
}
