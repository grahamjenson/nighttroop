package api_test

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/utils/consts"
)

// A Loop remote command to a device token Apple refuses as one of the other environment, or of another app, is the
// registration's mistake, not the push service's: it answers 409 with what to mend, as a test push does, and the
// registration is kept with it. Only a refusal that is Apple's own answers 502.
func TestALoopRemoteCommandToAWrongTokenAnswers409(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		reason  string
		want    int
		message string
	}{
		{"a token of the other environment", http.StatusBadRequest, "BadDeviceToken", http.StatusConflict,
			"Loop notification failed: Apple refused the device token (400 BadDeviceToken): it is not a token of this registration's environment"},
		{"a token of another app", http.StatusBadRequest, "DeviceTokenNotForTopic", http.StatusConflict,
			"Loop notification failed: Apple refused the device token (400 DeviceTokenNotForTopic): it is a token of another app"},
		{"a refusal of Apple's own", http.StatusBadRequest, "PayloadTooLarge", http.StatusBadGateway, "Loop notification failed: "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pushes := refusingApplePush(t, tt.status, tt.reason)
			s := newEventsSite(t)
			created := s.request(consts.FIRST_ADMIN_NAME, consts.IdentityRoleAdmin, http.MethodPost, "/settings/push-credentials", fmt.Sprintf(
				`{"name": "loop", "provider": "apns", "team_or_project_id": "TEAM123456", "key_id": "ABC123DEFG", "apps": ["loop"], "secret": %q}`, testAPNsKey))
			require.Equal(t, http.StatusCreated, created.StatusCode)
			// A TestFlight build of Loop that says it is a development build
			registered := s.request(consts.FIRST_PWD_NAME, consts.IdentityRoleDevicePWDPhone, http.MethodPost, "/settings/push-registrations",
				`{"app": "loop", "provider": "apns", "bundle_id": "com.TEAM123456.loopkit.Loop", "production": false, "token": "`+strings.Repeat("a1", 32)+`"}`)
			require.Equal(t, http.StatusCreated, registered.StatusCode)

			resp, err := s.client.Post("http://"+s.site.SiteDB.Subdomain+".ns.localhost/api/v2/notifications/loop?token="+s.site.PwdNSToken,
				"application/json", strings.NewReader(`{"eventType": "Remote Bolus Entry", "remoteBolus": "1.0", "otp": "123456"}`))
			require.NoError(t, err)
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, tt.want, resp.StatusCode, string(body))
			require.Contains(t, string(body), tt.message)
			require.EqualValues(t, 1, pushes.Load(), "a refusal that cannot pass is sent once")

			devices := s.request(consts.FIRST_ADMIN_NAME, consts.IdentityRoleAdmin, http.MethodGet, "/settings/push-devices", "")
			listed, err := io.ReadAll(devices.Body)
			require.NoError(t, err)
			require.Contains(t, string(listed), "com.TEAM123456.loopkit.Loop", "the registration is kept")
			require.Contains(t, string(listed), tt.reason, "the registration says why Apple refused the command")
		})
	}
}
