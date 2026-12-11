package api_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/background/check_alarms"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/push"
)

// applePushBodies sends the server's Apple pushes to a server that keeps the body of each, by its device token
func applePushBodies(t *testing.T) (of func(token string) []string) {
	var mu sync.Mutex
	bodies := map[string][]string{}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var payload struct {
			APS struct {
				Alert push.Alert `json:"alert"`
			} `json:"aps"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		mu.Lock()
		defer mu.Unlock()
		token := strings.TrimPrefix(r.URL.Path, "/3/device/")
		bodies[token] = append(bodies[token], payload.APS.Alert.Body)
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	apns := push.DefaultAPNs
	push.DefaultAPNs = &push.APNs{Client: server.Client(), Host: server.URL}
	t.Cleanup(func() { push.DefaultAPNs = apns })
	return func(token string) []string {
		mu.Lock()
		defer mu.Unlock()
		return bodies[token]
	}
}

// A household reads its alarm pushes in its own units. An admin adds a device for T1D Carer, as the Add Device modal
// does, which sets the device's own units to mg/dL for the Nightscout API. The app signs in with its Nightscout
// token and registers for pushes. Its urgent low and the clear are pushed in the site's units, and its Nightscout API
// stays in mg/dL. The admin, a person who chose the other units for themself, is pushed the same alarm in their own.
func TestAT1DCarerDeviceIsPushedGlucoseInTheSitesUnits(t *testing.T) {
	inMmol, inMgdl := [2]string{"Glucose 2.2 mmol/L.", "Glucose 6.1 mmol/L."}, [2]string{"Glucose 40 mg/dL.", "Glucose 110 mg/dL."}
	tests := []struct {
		site, admin  consts.Units
		device, self [2]string
	}{
		{consts.UnitsMMOLL, consts.UnitsMGDL, inMmol, inMgdl},
		{consts.UnitsMGDL, consts.UnitsMMOLL, inMgdl, inMmol},
	}
	for _, test := range tests {
		t.Run("a site of "+string(test.site), func(t *testing.T) {
			bodies := applePushBodies(t)
			s := newEventsSite(t)
			site := s.site.SiteDB.Subdomain
			admin := func(method, path, body string, want int) string {
				resp := s.request(consts.FIRST_ADMIN_NAME, consts.IdentityRoleAdmin, method, path, body)
				raw, _ := io.ReadAll(resp.Body)
				require.Equal(t, want, resp.StatusCode, "%s %s: %s", method, path, raw)
				return string(raw)
			}
			admin(http.MethodPost, "/settings/site", fmt.Sprintf(`{"units":%q}`, test.site), 200)
			var created struct {
				Result struct {
					ID      int64  `json:"id"`
					NSToken string `json:"ns_token"`
				} `json:"result"`
			}
			require.NoError(t, json.Unmarshal([]byte(admin(http.MethodPost, "/settings/identities", `{"name":"t1dcarer","role":"device_read_write","client":"t1dcarer"}`, 201)), &created))
			admin(http.MethodPost, fmt.Sprintf("/settings/identity-settings/%d", created.Result.ID), `{"alarm_urgent_low_enabled":"true"}`, 200)
			admin(http.MethodPost, "/settings/identity", fmt.Sprintf(`{"units":%q,"alarm_urgent_low_enabled":"true"}`, test.admin), 200)
			admin(http.MethodPost, "/settings/push-credentials", fmt.Sprintf(`{"name":"carer","provider":"apns","team_or_project_id":"TEAM123456","key_id":"ABC123DEFG","apps":["t1dcarer"],"secret":%q}`, testAPNsKey), 201)
			deviceToken, adminToken := strings.Repeat("a1", 32), strings.Repeat("b2", 32)
			registration := `{"app":"t1dcarer","provider":"apns","bundle_id":"nz.t1d.carer","production":true,"token":%q}`
			admin(http.MethodPost, "/settings/push-registrations", fmt.Sprintf(registration, adminToken), 201)

			// The app has only its Nightscout token: it asks for a JWT, and sends it as T1D Carer does
			var jwt struct {
				Token string `json:"token"`
			}
			device := func(method, url, body string, want int, into any) {
				req, err := http.NewRequest(method, url, strings.NewReader(body))
				require.NoError(t, err)
				if jwt.Token != "" {
					req.Header.Set("Authorization", "bearer "+jwt.Token)
				}
				req.Header.Set("Accept", "application/json")
				req.Header.Set("Content-Type", "application/json")
				resp, err := s.client.Do(req)
				require.NoError(t, err)
				defer resp.Body.Close()
				raw, _ := io.ReadAll(resp.Body)
				require.Equal(t, want, resp.StatusCode, "%s %s: %s", method, url, raw)
				if into != nil {
					require.NoError(t, json.Unmarshal(raw, into))
				}
			}
			ns := "http://" + site + ".ns.localhost"
			device(http.MethodGet, ns+"/api/v2/authorization/request/token="+created.Result.NSToken, "", 200, &jwt)
			device(http.MethodPost, "http://"+site+".localhost/settings/push-registrations", fmt.Sprintf(registration, deviceToken), 201, nil)

			checker := check_alarms.NewChecker(s.config, s.controlDB)
			for _, mgdl := range []int{40, 110} {
				entry := fmt.Sprintf(`[{"type":"sgv","sgv":%d,"date":%d}]`, mgdl, time.Now().UnixMilli())
				resp, err := s.client.Post(ns+"/api/v1/entries?token="+s.site.PwdNSToken, "application/json", strings.NewReader(entry))
				require.NoError(t, err)
				resp.Body.Close()
				require.Equal(t, 200, resp.StatusCode)
				require.NoError(t, checker.Check(t.Context(), false))
			}
			require.True(t, checker.Stop(10*time.Second))
			said := func(readings [2]string) []string {
				return []string{readings[0] + " The alarm started on " + site + ".", readings[1] + " The alarm cleared on " + site + "."}
			}
			require.Equal(t, said(test.device), bodies(deviceToken))
			require.Equal(t, said(test.self), bodies(adminToken))

			// What the app reads from the Nightscout API is as it was: mg/dL
			var status struct {
				Settings struct {
					Units string `json:"units"`
				} `json:"settings"`
			}
			device(http.MethodGet, ns+"/api/v1/status.json", "", 200, &status)
			require.Equal(t, "mg/dl", status.Settings.Units)
			var entries []struct {
				SGV float64 `json:"sgv"`
			}
			device(http.MethodGet, ns+"/api/v1/entries.json?count=1", "", 200, &entries)
			require.Len(t, entries, 1)
			require.Equal(t, 110.0, entries[0].SGV)
		})
	}
}
