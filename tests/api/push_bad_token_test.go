package api_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/background/check_alarms"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/push"
)

// refusingApplePush sends the server's Apple pushes to a server that refuses each with the status and reason, and is
// how many it got
func refusingApplePush(t *testing.T, status int, reason string) *atomic.Int64 {
	var pushes atomic.Int64
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		pushes.Add(1)
		w.WriteHeader(status)
		_, _ = fmt.Fprintf(w, `{"reason":%q}`, reason)
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	apns := push.DefaultAPNs
	push.DefaultAPNs = &push.APNs{Client: server.Client(), Host: server.URL}
	t.Cleanup(func() { push.DefaultAPNs = apns })
	return &pushes
}

// A TestFlight build registered as a development build, or a debug build as a production one, has a token of the
// other environment, which Apple refuses with 400 BadDeviceToken. Its registration is kept and says what is wrong,
// after an alarm push and after a test push, which is sent once. Only a token Apple says is gone (410) is deleted.
func TestAPushTokenOfTheWrongEnvironmentKeepsItsRegistration(t *testing.T) {
	const wrongEnvironment = "Apple refused the device token (400 BadDeviceToken): it is not a token of this registration's environment. " +
		"The app's build type (debug, or TestFlight and App Store) or its production flag is probably wrong"
	tests := []struct {
		name      string
		status    int
		reason    string
		kept      bool
		lastError string
		// testStatus is what the test push answers
		testStatus int
	}{
		{"a token of the other environment", http.StatusBadRequest, "BadDeviceToken", true, wrongEnvironment, http.StatusConflict},
		{"a token of another app", http.StatusBadRequest, "DeviceTokenNotForTopic", true,
			"Apple refused the device token (400 DeviceTokenNotForTopic): it is a token of another app. The registration's bundle ID is probably wrong", http.StatusConflict},
		{"an app removed from its device", http.StatusGone, "Unregistered", false, "", http.StatusGone},
		{"a token that expired", http.StatusGone, "ExpiredToken", false, "", http.StatusGone},
	}
	for _, tt := range tests {
		for _, how := range []string{"alarm push", "test push"} {
			t.Run(tt.name+", "+how, func(t *testing.T) {
				pushes := refusingApplePush(t, tt.status, tt.reason)
				s := newEventsSite(t)
				site := s.site.SiteDB.Subdomain
				admin := func(method, path, body string) (int, string) {
					resp := s.request(consts.FIRST_ADMIN_NAME, consts.IdentityRoleAdmin, method, path, body)
					raw, err := io.ReadAll(resp.Body)
					require.NoError(t, err)
					return resp.StatusCode, string(raw)
				}
				status, body := admin(http.MethodPost, "/settings/push-credentials", fmt.Sprintf(
					`{"name": "carer", "provider": "apns", "team_or_project_id": "TEAM123456", "key_id": "ABC123DEFG", "apps": ["t1dcarer"], "secret": %q}`, testAPNsKey))
				require.Equal(t, http.StatusCreated, status, body)
				status, body = admin(http.MethodPost, "/settings/identities", `{"name": "carer", "role": "device_read_write"}`)
				require.Equal(t, http.StatusCreated, status, body)
				// A TestFlight build that says it is a development build
				registered := s.request("carer", consts.IdentityRoleDeviceReadWrite, http.MethodPost, "/settings/push-registrations",
					`{"app": "t1dcarer", "provider": "apns", "bundle_id": "nz.t1d.carer", "production": false, "token": "`+strings.Repeat("a1", 32)+`"}`)
				require.Equal(t, http.StatusCreated, registered.StatusCode)
				registration, err := s.controlDB.Queries.SearchPushRegistrations(t.Context(), controldb.SearchPushRegistrationsParams{SiteID: site, Limit: 10})
				require.NoError(t, err)
				require.Len(t, registration, 1)

				if how == "test push" {
					status, body = admin(http.MethodPost, fmt.Sprintf("/settings/push-registrations/%d/test", registration[0].ID), "")
					require.Equal(t, tt.testStatus, status, body)
					if tt.kept {
						require.Contains(t, body, tt.lastError, "the admin is told at once what is wrong")
					}
				} else {
					// The checker checks the sites that change after it is made
					checker := check_alarms.NewChecker(s.config, s.controlDB)
					status, body = admin(http.MethodPost, fmt.Sprintf("/settings/identity-settings/%d", registration[0].IdentityID), `{"alarm_urgent_low_enabled":"true"}`)
					require.Equal(t, http.StatusOK, status, body)
					resp, err := s.client.Post("http://"+site+".ns.localhost/api/v1/entries?token="+s.site.PwdNSToken, "application/json",
						strings.NewReader(fmt.Sprintf(`[{"type":"sgv","sgv":40,"date":%d}]`, time.Now().UnixMilli())))
					require.NoError(t, err)
					resp.Body.Close()
					require.Equal(t, http.StatusOK, resp.StatusCode)
					require.NoError(t, checker.Check(t.Context(), false))
					require.True(t, checker.Stop(10*time.Second))
				}
				require.EqualValues(t, 1, pushes.Load(), "a refusal that cannot pass is sent once")

				status, body = admin(http.MethodGet, "/settings/push-devices", "")
				require.Equal(t, http.StatusOK, status, body)
				if !tt.kept {
					require.NotContains(t, body, "nz.t1d.carer", "a token that is gone is deleted")
					return
				}
				require.Contains(t, body, "nz.t1d.carer", "the registration is still listed")
				require.Contains(t, body, tt.lastError)
			})
		}
	}
}
