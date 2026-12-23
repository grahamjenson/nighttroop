package can

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/utils/consts"
)

// Each check of can.yml is one that a Go func asks for, and each role of the code is a role of the file
func TestRulesAreTheOnesTheServerUses(t *testing.T) {
	assert.Empty(t, Unasked(), "checks of can.yml that no Go func asks for")
	for _, role := range identityRoles {
		assert.Contains(t, TheRules.SiteRoles, string(role))
	}
	assert.Len(t, TheRules.SiteRoles, len(identityRoles))
	for _, role := range controlRoles {
		assert.Contains(t, TheRules.ControlRoles, string(role))
	}
	assert.Len(t, TheRules.ControlRoles, len(controlRoles))
	assert.Panics(t, func() { siteCheck("fly") }, "a check that the file does not have")
	assert.Panics(t, func() { storesOf("secrets") }, "stores that the file does not have")
}

// A role that the file does not have is given no sign in by a token, as each other check gives it nothing
func TestUnknownRoleUsesNoNightscoutToken(t *testing.T) {
	assert.False(t, IdentityUseNightscoutToken(consts.IdentityRole("owner"), false))
	assert.False(t, IdentityRegisterLoop(identity(consts.IdentityRole("owner"))))
}

// What NightscoutPermissions gives is a copy, so a caller that changes it does not change the rules
func TestNightscoutPermissionsAreACopy(t *testing.T) {
	permissions, err := NightscoutPermissions(consts.IdentityRoleUser, nil)
	require.NoError(t, err)
	permissions[0] = "api:*:none"
	again, _ := NightscoutPermissions(consts.IdentityRoleUser, nil)
	assert.Equal(t, []string{"api:*:*"}, again)
}

// A file that cannot be the rules is refused, so the server does not start with it
func TestLoadRefusesAFileThatIsNotRules(t *testing.T) {
	const roles = "site_roles: {admin: A, user: U}\ncontrol_roles: {admin: A}\n"
	const stores = "stores: {data: {description: D, read: [admin]}}\n"
	_, err := Load([]byte(roles + stores))
	require.NoError(t, err)
	for why, yml := range map[string]string{
		"a check of a role it does not have":     roles + stores + "site: {fly: {description: F, roles: [pilot]}}",
		"a control check of a site role":         roles + stores + "control: {fly: {description: F, roles: [user]}}",
		"a check that does not say what it is":   roles + stores + "site: {fly: {roles: [admin]}}",
		"stores of a role it does not have":      roles + "stores: {data: {description: D, change: [pilot]}}",
		"stores that do not say what they are":   roles + "stores: {data: {read: [admin]}}",
		"no stores for each other store":         roles + "stores: {a: {description: D, stores: [x]}}",
		"two groups for each other store":        roles + "stores: {a: {description: D}, b: {description: D}}",
		"a store in two groups":                  roles + "stores: {data: {description: D}, a: {description: D, stores: [x]}, b: {description: D, stores: [x]}}",
		"permissions of a role it does not have": roles + stores + "nightscout: {roles: {pilot: [\"api:*:*\"]}}",
		"a client of a role it does not have":    roles + stores + "client_roles: {loop: pilot}",
		"not YAML":                               "site: [",
	} {
		_, err := Load([]byte(yml))
		assert.Error(t, err, why)
	}
}
