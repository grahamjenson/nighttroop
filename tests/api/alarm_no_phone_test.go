package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/background/check_alarms"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/push"
)

const (
	noPhoneToken1 = "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"
	noPhoneToken2 = "b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2"
)

// refusingApple is Apple's push service, which answers the pushes to a device token with the answer set for it, a
// status and a reason, and the others with 200. It is how many pushes it got.
func refusingApple(t *testing.T, answers map[string][2]string) func() int {
	var mu sync.Mutex
	got := 0
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got++
		mu.Unlock()
		if answer, ok := answers[strings.TrimPrefix(r.URL.Path, "/3/device/")]; ok {
			var status int
			_, _ = fmt.Sscan(answer[0], &status)
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"reason":"` + answer[1] + `"}`))
		}
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	apns := push.DefaultAPNs
	push.DefaultAPNs = &push.APNs{Client: server.Client(), Host: server.URL}
	t.Cleanup(func() { push.DefaultAPNs = apns })
	return func() int {
		mu.Lock()
		defer mu.Unlock()
		return got
	}
}

// noPhoneSite is a site whose admin added a Caregiver device, "carer", which signed in with its Nightscout token
type noPhoneSite struct {
	t      *testing.T
	s      *eventsSite
	carer  int64
	bearer string
}

func (n *noPhoneSite) admin(method, path, body string) (int, string) {
	resp := n.s.request(consts.FIRST_ADMIN_NAME, consts.IdentityRoleAdmin, method, path, body)
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func newNoPhoneSite(t *testing.T) *noPhoneSite {
	n := &noPhoneSite{t: t, s: newEventsSite(t)}
	status, body := n.admin(http.MethodPost, "/settings/identities", `{"name":"carer","role":"device_read_write"}`)
	require.Equal(t, 201, status, body)
	var created struct {
		Result struct {
			ID      int64  `json:"id"`
			NSToken string `json:"ns_token"`
		} `json:"result"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &created))
	n.carer = created.Result.ID
	resp, err := n.s.client.Get("http://" + n.s.site.SiteDB.Subdomain + ".ns.localhost/api/v2/authorization/request/token=" + created.Result.NSToken)
	require.NoError(t, err)
	defer resp.Body.Close()
	var jwt struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&jwt))
	require.NotEmpty(t, jwt.Token)
	n.bearer = jwt.Token
	return n
}

// credential gives the site an APNs key for T1D Carer, as its admin does in Push Credentials
func (n *noPhoneSite) credential() {
	secret, _ := json.Marshal(testAPNsKey)
	status, body := n.admin(http.MethodPost, "/settings/push-credentials", `{"name":"carer ios","provider":"apns","team_or_project_id":"A88934VP44","key_id":"ABC123DEFG","apps":["t1dcarer"],"bundle_ids":["nz.t1d.carer"],"secret":`+string(secret)+`}`)
	require.Equal(n.t, 201, status, body)
}

// register registers the device's token, as the app does with its own JWT
func (n *noPhoneSite) register(token string) {
	req, err := http.NewRequest(http.MethodPost, "http://"+n.s.site.SiteDB.Subdomain+".localhost/settings/push-registrations",
		strings.NewReader(`{"app":"t1dcarer","provider":"apns","bundle_id":"nz.t1d.carer","production":true,"token":"`+token+`"}`))
	require.NoError(n.t, err)
	req.Header.Set("Authorization", "Bearer "+n.bearer)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := n.s.client.Do(req)
	require.NoError(n.t, err)
	defer resp.Body.Close()
	require.Equal(n.t, 201, resp.StatusCode)
}

// urgentLow turns the device's urgent low on, uploads a reading of 40 mg/dL as the loop's phone does, checks the
// site's alarms, and waits for the pushes
func (n *noPhoneSite) urgentLow() {
	status, body := n.admin(http.MethodPost, fmt.Sprintf("/settings/identity-settings/%d", n.carer), `{"alarm_urgent_low_enabled":"true"}`)
	require.Equal(n.t, 200, status, body)
	checker := check_alarms.NewChecker(n.s.config, n.s.controlDB)
	url := "http://" + n.s.site.SiteDB.Subdomain + ".ns.localhost/api/v1/entries?token=" + n.s.site.PwdNSToken
	resp, err := n.s.client.Post(url, "application/json", strings.NewReader(fmt.Sprintf(`[{"type":"sgv","sgv":40,"date":%d}]`, time.Now().UnixMilli())))
	require.NoError(n.t, err)
	resp.Body.Close()
	require.Equal(n.t, 200, resp.StatusCode)
	require.NoError(n.t, checker.Check(n.t.Context(), false))
	require.True(n.t, checker.Stop(10*time.Second))
}

// noPhoneError is an error of a site's Errors page, as JSON
type noPhoneError struct {
	Message      string  `json:"message"`
	IdentityID   *int64  `json:"identity_id"`
	IdentityName *string `json:"identity_name"`
	Attributes   struct {
		Kind     string `json:"kind"`
		Identity string `json:"identity"`
		Alarm    string `json:"alarm"`
		Reason   string `json:"reason"`
	} `json:"attributes"`
}

// errors are the errors of the site's Errors page of the kind, as its admin reads them
func (n *noPhoneSite) errors(kind string) []noPhoneError {
	status, body := n.admin(http.MethodGet, "/logs/errors?type="+kind, "")
	require.Equal(n.t, 200, status, body)
	var page struct {
		Result struct {
			Items []noPhoneError `json:"items"`
		} `json:"result"`
	}
	require.NoError(n.t, json.Unmarshal([]byte(body), &page))
	return page.Result.Items
}

// page is a page of the site as its admin's browser shows it, with its text as written
func (n *noPhoneSite) page(path string) string {
	s := n.s
	row, err := s.controlDB.Queries.GetSiteIdentity(n.t.Context(), controldb.GetSiteIdentityParams{SiteID: s.site.SiteDB.Subdomain, Name: consts.FIRST_ADMIN_NAME})
	require.NoError(n.t, err)
	jwt, _, err := s.config.Security.GenerateUserJWTToken(s.site.SiteDB.Subdomain, consts.FIRST_ADMIN_NAME, string(consts.IdentityRoleAdmin), row.CredentialsChangedAt)
	require.NoError(n.t, err)
	ctx, cancel := context.WithTimeout(n.t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+s.site.SiteDB.Subdomain+".localhost"+path, nil)
	require.NoError(n.t, err)
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("Accept", "text/html")
	resp, err := s.client.Do(req)
	require.NoError(n.t, err)
	defer resp.Body.Close()
	require.Equal(n.t, 200, resp.StatusCode)
	raw, _ := io.ReadAll(resp.Body)
	return html.UnescapeString(string(raw))
}

// An urgent low that starts and reaches no phone by push is one error of the site, which says whose alarm it is and
// why, in each way a push reaches no phone. The Alarm Events page says the same in words. Another site of the server
// has no error and no event of it. An identity need not have a phone, so with no device registered there is no error.
func TestAnAlarmThatReachesNoPhoneIsAnErrorOfItsSite(t *testing.T) {
	const tokenRefused = "the push service refused the device's token: it is no longer registered, or it is not of this app"
	cases := []struct {
		name       string
		credential bool
		register   bool
		answer     [2]string
		pushes     int
		reason     string
		says       string
	}{
		{"no device registered", true, false, [2]string{}, 0, "no_device", "no device is registered for pushes"},
		{"registered, no push credential for the app", false, true, [2]string{}, 0, "no_credential", "a device is registered, but there is no Push Credential for its app"},
		{"410 Unregistered", true, true, [2]string{"410", "Unregistered"}, 1, "token", tokenRefused},
		{"400 BadDeviceToken", true, true, [2]string{"400", "BadDeviceToken"}, 1, "token", tokenRefused},
		{"403 InvalidProviderToken", true, true, [2]string{"403", "InvalidProviderToken"}, 1, "credential", "the push service refused the Push Credential"},
		{"400 DeviceTokenNotForTopic", true, true, [2]string{"400", "DeviceTokenNotForTopic"}, 1, "token", tokenRefused},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			pushes := refusingApple(t, map[string][2]string{noPhoneToken1: test.answer})
			n := newNoPhoneSite(t)
			other, err := n.s.controlDB.CreateSite(t.Context())
			require.NoError(t, err)
			if test.credential {
				n.credential()
			}
			if test.register {
				n.register(noPhoneToken1)
			}
			require.Empty(t, n.errors("alarm_push"))
			n.urgentLow()
			require.Equal(t, test.pushes, pushes())
			require.Contains(t, n.page("/data/alarm-events"), "Reached no phone: "+test.says)
			if test.reason == "no_device" {
				require.Empty(t, n.errors("alarm_push"))
				return
			}

			errors := n.errors("alarm_push")
			require.Len(t, errors, 1, "one error for the start of the alarm")
			require.Equal(t, "The Urgent low alarm of carer started and reached no phone by push: "+test.says, errors[0].Message)
			require.Equal(t, "alarm_push", errors[0].Attributes.Kind)
			require.Equal(t, test.reason, errors[0].Attributes.Reason)
			require.Equal(t, "urgent_low", errors[0].Attributes.Alarm)
			require.Equal(t, "carer", errors[0].Attributes.Identity)
			// It is the device's error, so the Errors of its Manage menu list it
			require.Equal(t, n.carer, *errors[0].IdentityID)
			require.Equal(t, "carer", *errors[0].IdentityName)
			require.NotContains(t, errors[0].Message, noPhoneToken1)

			// The Errors page says what it means
			require.Contains(t, n.page("/logs/errors"), errors[0].Message)

			// The other site is told nothing, and its admin is not given this site's error
			theirs := &noPhoneSite{t: t, s: &eventsSite{t: t, config: n.s.config, controlDB: n.s.controlDB, site: other, router: n.s.router, client: n.s.client}}
			require.Empty(t, theirs.errors("alarm_push"))
			require.NotContains(t, theirs.page("/logs/errors"), "reached no phone")
			require.NotContains(t, theirs.page("/data/alarm-events"), "Reached no phone")
		})
	}
}

// An alarm that reaches one of the identity's devices is no error of the site: the Alarm Events page says how many
// devices it was sent to, and why not the other
func TestAnAlarmThatReachesADeviceIsNoError(t *testing.T) {
	cases := []struct {
		name    string
		answers map[string][2]string
		says    string
	}{
		{"both devices", nil, "Sent to 2 devices"},
		{"one of two devices", map[string][2]string{noPhoneToken1: {"410", "Unregistered"}},
			"Sent to 1 of 2 devices: the push service refused the device's token: it is no longer registered, or it is not of this app"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			pushes := refusingApple(t, test.answers)
			n := newNoPhoneSite(t)
			n.credential()
			n.register(noPhoneToken1)
			n.register(noPhoneToken2)
			n.urgentLow()
			require.Equal(t, 2, pushes())
			require.Empty(t, n.errors("alarm_push"))
			page := n.page("/data/alarm-events")
			require.Contains(t, page, test.says)
			require.NotContains(t, page, "Reached no phone")
		})
	}
}
