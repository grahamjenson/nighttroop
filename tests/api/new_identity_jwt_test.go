package api_test

import (
	"crypto/sha1"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/utils/consts"
)

// A device made a moment ago gets a JWT with the SHA1 of its Nightscout token, as xDrip+ sends it and which no
// password check slows, and the JWT works: it is not refused as issued before the device's credentials were made.
// A site has room for 5 more devices, so 4 sites make 20.
func TestNewDeviceJWTWorksAtOnce(t *testing.T) {
	for range 4 {
		s := newEventsSite(t)
		nightscout := "http://" + s.site.SiteDB.Subdomain + ".ns.localhost"
		for i := range 5 {
			resp := s.request(consts.FIRST_ADMIN_NAME, consts.IdentityRoleAdmin, http.MethodPost, "/settings/identities",
				fmt.Sprintf(`{"name": "kitchen%d", "role": "device_read"}`, i))
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, http.StatusCreated, resp.StatusCode, string(body))
			var created struct {
				Result struct {
					NSToken string `json:"ns_token"`
				} `json:"result"`
			}
			require.NoError(t, json.Unmarshal(body, &created))
			require.NotEmpty(t, created.Result.NSToken)

			resp, err = s.client.Get(fmt.Sprintf("%s/api/v2/authorization/request/%x", nightscout, sha1.Sum([]byte(created.Result.NSToken))))
			require.NoError(t, err)
			var authorization struct {
				Token string `json:"token"`
			}
			err = json.NewDecoder(resp.Body).Decode(&authorization)
			resp.Body.Close()
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, resp.StatusCode)

			req, err := http.NewRequest(http.MethodGet, nightscout+"/api/v1/entries.json", nil)
			require.NoError(t, err)
			req.Header.Set("Authorization", "Bearer "+authorization.Token)
			resp, err = s.client.Do(req)
			require.NoError(t, err)
			resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode, "device %d's new JWT", i)
		}
	}
}
