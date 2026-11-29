package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/consts"
)

// testAPNsKey is a .p8 file no Apple account has
const testAPNsKey = "-----BEGIN PRIVATE KEY-----\nMIGHAgEAMBMGByqGSM49AgEGCCqGSM49AwEHBG0wawIBAQQgofoAD0qFTDB8eVl2\nLKYt19HfOaUvrvTYGMMR98DDoDihRANCAAROFNjYuI2rlnHoAy4UP4PVhQiFxz1L\nSaETlxByVnuzazzPdJ6qtAO+GOvUV5lPZn62Rv3vFb9ozLi/OFfob09a\n-----END PRIVATE KEY-----\n"

// A read only device's test pushes do not stop Loop's remote commands, which spend the same push limit of the site:
// a test push with no credential to send it with spends none of the limit, and the test pushes that are sent leave
// half of it for the commands
func TestTestPushesLeaveRemoteCommandsTheirPushes(t *testing.T) {
	fakeApplePush(t)
	s := newEventsSite(t)
	settings := s.config.RateLimiters.Settings()
	burst := settings[slices.IndexFunc(settings, func(r config.RateSetting) bool { return r.Name == "site_push" })].Rate.Burst
	require.GreaterOrEqual(t, burst, 4)

	// post is the ID of what an identity of the site creates at path
	post := func(identity string, role consts.IdentityRole, path string, body map[string]any) int64 {
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		resp := s.request(identity, role, http.MethodPost, path, string(raw))
		require.Equal(t, http.StatusCreated, resp.StatusCode, path)
		var created struct {
			Result struct {
				ID int64 `json:"id"`
			} `json:"result"`
		}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&created))
		return created.Result.ID
	}
	admin := func(path string, body map[string]any) {
		post(consts.FIRST_ADMIN_NAME, consts.IdentityRoleAdmin, path, body)
	}
	credential := func(app string) {
		admin("/settings/push-credentials", map[string]any{"name": app, "provider": "apns", "team_or_project_id": "TEAM123456",
			"key_id": "ABC123DEFG", "apps": []string{app}, "secret": testAPNsKey})
	}
	registration := func(app, bundleID, token string) map[string]any {
		return map[string]any{"app": app, "provider": "apns", "bundle_id": bundleID, "production": true, "token": strings.Repeat(token, 32)}
	}

	// The PWD phone's Loop takes the remote commands, and the site has Loop's APNs key. A read only device registers
	// an app of its own, which the site has no credential for.
	admin("/settings/identities", map[string]any{"name": "kitchen", "role": "device_read"})
	post(consts.FIRST_PWD_NAME, consts.IdentityRoleDevicePWDPhone, "/settings/push-registrations", registration("loop", "com.TEAM123456.loopkit.Loop", "a1"))
	kitchen := post("kitchen", consts.IdentityRoleDeviceRead, "/settings/push-registrations", registration("t1dcarer", "nz.t1d.carer", "b2"))
	credential("loop")

	testPush := func() int {
		return s.request("kitchen", consts.IdentityRoleDeviceRead, http.MethodPost, fmt.Sprintf("/settings/push-registrations/%d/test", kitchen), "").StatusCode
	}
	// command is the status of a remote bolus the PWD phone's token sends, as a caregiver's app does
	command := func() int {
		url := "http://" + s.site.SiteDB.Subdomain + ".ns.localhost/api/v2/notifications/loop?token=" + s.site.PwdNSToken
		resp, err := s.client.Post(url, "application/json", strings.NewReader(`{"eventType": "Remote Bolus Entry", "remoteBolus": "1.0", "otp": "123456"}`))
		require.NoError(t, err)
		defer resp.Body.Close()
		return resp.StatusCode
	}

	// As many test pushes as the limit's burst, none of which can be sent, and a command is still pushed
	for i := range burst {
		require.Equal(t, http.StatusBadRequest, testPush(), "test push %d with no credential", i)
	}
	require.Equal(t, http.StatusOK, command(), "a remote command after test pushes that were not sent")

	// Once its app has a credential, its test pushes are sent until they are refused, with half the burst left
	credential("t1dcarer")
	sent := 0
	for testPush() == http.StatusOK {
		sent++
		require.Less(t, sent, 2*burst, "test pushes are never refused")
	}
	require.Positive(t, sent)
	require.Equal(t, http.StatusTooManyRequests, testPush())
	for i := range burst / 2 {
		require.Equal(t, http.StatusOK, command(), "remote command %d after test pushes that were sent", i)
	}
}
