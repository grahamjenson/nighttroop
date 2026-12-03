package controldb_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/consts"
	utilerrors "nighttroop.t1d.nz/utils/errors"
	"nighttroop.t1d.nz/utils/testutils"
)

// Each known role is stored. A control identity cannot be stored with a role the code does not know, whichever way it
// is made. A site identity's roles are not listed in the control DB, so a new role needs no migration: the DB refuses
// only one with no role, the one writer of a role (data/db CreateSiteIdentity) refuses one the code does not know,
// and utils/can gives such a role nothing (TestAnIdentityWithARoleTheCodeDoesNotKnowCanDoNothing, TestUnknownRole)
func TestIdentityRolesKnown(t *testing.T) {
	_, control, site := testutils.NewControlDBWithSite(t)
	q, ctx, siteID := control.Queries, t.Context(), site.SiteDB.Subdomain
	siteIdentity := func(name string, role consts.IdentityRole) error {
		return q.CreateSiteIdentity(ctx, controldb.CreateSiteIdentityParams{SiteID: siteID, Name: name, PasswordHash: "hash",
			TotpSecretEnc: "secret", Role: role, CreatedByIdentityName: "test"})
	}
	controlIdentity := func(name string, role consts.ControlRole) error {
		return q.CreateControlIdentity(ctx, controldb.CreateControlIdentityParams{Name: name, PasswordHash: "hash",
			TotpSecretEnc: "secret", Role: role, CreatedByIdentityName: "test"})
	}
	for _, role := range consts.IdentityRoles {
		require.NoError(t, siteIdentity("known-"+string(role), role), role)
	}
	for _, role := range []consts.ControlRole{consts.ControlRoleAdmin, consts.ControlRoleRead} {
		require.NoError(t, controlIdentity("known-"+string(role), role), role)
	}

	require.NoError(t, siteIdentity("unknown", "owner"), "the DB lists no roles of a site's identities")
	for _, err := range []error{siteIdentity("empty", ""), siteIdentity("long", consts.IdentityRole(strings.Repeat("r", 33))),
		controlIdentity("unknown", "owner"), controlIdentity("empty", "")} {
		require.Error(t, err)
		require.True(t, utilerrors.IsSQLConstraintCheck(err), err.Error())
	}
}
