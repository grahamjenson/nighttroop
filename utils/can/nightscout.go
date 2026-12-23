package can

// nightscout.go: the Nightscout API. Who has a Nightscout token and may sign in with one, the Nightscout permissions of
// each role and what they grant, and who pairs AAPS clients as Nightscout subjects.

import (
	"fmt"
	"slices"
	"strings"

	"nighttroop.t1d.nz/utils/consts"
)

// CaregiverNightscoutPermissions are a read and write device's, the token of a carer's or follower's app such as
// LoopFollow or Nightguard: it reads everything and writes treatments, as Nightscout's careportal does, a device status
// and settings. It cannot add, change or delete the readings, profiles or device statuses that the PWD phone uploads
var CaregiverNightscoutPermissions = TheRules.Nightscout.Roles[string(consts.IdentityRoleDeviceReadWrite)]

// The roles of each check, from can.yml
var (
	haveNightscoutToken = siteCheck("have_nightscout_token")
	useNightscoutToken  = siteCheck("use_nightscout_token")
	authorizeDevices    = siteCheck("authorize_devices")
)

// NightscoutPermissions are the Nightscout permissions of the role and the client it was added for, e.g. "api:*:read".
// A role with none (an admin or a clinician) cannot use the Nightscout API, so it is an error.
//
// The Nightscout collections are entries, treatments, devicestatus, profile, settings, food and properties. A
// permission is "api:<collection>:<read|create|update|delete|admin>", and "*" matches any part.
func NightscoutPermissions(role consts.IdentityRole, client *string) ([]string, error) {
	permissions, ok := TheRules.Nightscout.Roles[string(role)]
	if !ok {
		return nil, fmt.Errorf("unknown identity role: %s", role)
	}
	if client != nil {
		if ofClient, ok := TheRules.Nightscout.Clients[*client]; ok {
			permissions = ofClient
		}
	}
	return slices.Clone(permissions), nil
}

// NightscoutPermitted is whether the granted Nightscout permissions include the wanted one, e.g. "api:treatments:create".
// A granted "*" part matches any part, as Nightscout's Shiro permissions do.
func NightscoutPermitted(granted []string, wanted string) bool {
	return slices.ContainsFunc(granted, func(permission string) bool { return nightscoutPermissionMatch(permission, wanted) })
}

func nightscoutPermissionMatch(granted, wanted string) bool {
	if granted == "*" || granted == "api:*:*" {
		return true
	}
	gotParts := strings.Split(granted, ":")
	wantParts := strings.Split(wanted, ":")
	if len(gotParts) != len(wantParts) {
		return granted == wanted
	}
	for i := range gotParts {
		if gotParts[i] == "*" || gotParts[i] == "all" {
			continue
		}
		if gotParts[i] != wantParts[i] {
			return false
		}
	}
	return true
}

// IdentityHaveNightscoutToken is whether the role is given a Nightscout token: a user, a read only user and each device,
// not an admin, nor a clinician, who sees only the printable report. A role it does not know has none.
func IdentityHaveNightscoutToken(role consts.IdentityRole) bool {
	return slices.Contains(haveNightscoutToken, role)
}

// IdentityUseNightscoutToken is whether the identity may sign in with a Nightscout token (or its SHA1): not an admin,
// and not an identity with a TOTP secret, as a token has no TOTP code
func IdentityUseNightscoutToken(role consts.IdentityRole, hasTotpSecret bool) bool {
	return !hasTotpSecret && slices.Contains(useNightscoutToken, role)
}

// IdentityAuthorizeDevices is whether the role adds, lists and deletes the Nightscout subjects that AAPS pairs its
// clients with: only the PWD phone, the AAPS that pairs them
func IdentityAuthorizeDevices(role consts.IdentityRole) bool {
	return slices.Contains(authorizeDevices, role)
}
