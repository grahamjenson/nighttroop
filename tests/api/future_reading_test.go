package api_test

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils/consts"
)

// A row dated further ahead than a clock can be, as one written past the API's check, is not the current glucose: the
// summary, and Nightscout's pebble and properties, give the newest reading that is not, as the alarms do
func TestAReadingDatedFarAheadIsNotTheCurrentGlucose(t *testing.T) {
	s := newEventsSite(t)
	q, ctx, now := s.site.SiteDB.Queries(), t.Context(), time.Now().Truncate(time.Second)
	reading := func(id string, mgdl float64, at time.Time) {
		_, err := q.CreateGlucoseReading(ctx, sitedb.CreateGlucoseReadingParams{ID: id, Mgdl: mgdl, ReadingType: "sgv",
			OccurredAt: at.UnixMilli(), CreatedByIdentityName: "later"})
		require.NoError(t, err)
	}
	reading("now", 110, now.Add(-4*time.Minute))
	reading("ahead", 300, now.Add(2*time.Hour))
	get := func(url string, into any) {
		resp, err := s.client.Get(url)
		require.NoError(t, err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
		require.NoError(t, json.Unmarshal(body, into), string(body))
	}

	resp := s.request(consts.FIRST_ADMIN_NAME, consts.IdentityRoleAdmin, http.MethodGet, "/summary", "")
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var summary struct {
		Result struct {
			Items []struct {
				CurrentGlucose struct {
					ID string `json:"id"`
				} `json:"current_glucose"`
			} `json:"items"`
		} `json:"result"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&summary))
	require.Len(t, summary.Result.Items, 1)
	require.Equal(t, "now", summary.Result.Items[0].CurrentGlucose.ID)

	ns := "http://" + s.site.SiteDB.Subdomain + ".ns.localhost"
	var pebble struct {
		Bgs []struct {
			SGV string `json:"sgv"`
		} `json:"bgs"`
	}
	get(ns+"/pebble?units=mg&token="+s.site.PwdNSToken, &pebble)
	require.NotEmpty(t, pebble.Bgs)
	require.Equal(t, "110", pebble.Bgs[0].SGV)

	var properties struct {
		BGNow struct {
			Mean float64 `json:"mean"`
		} `json:"bgnow"`
	}
	get(ns+"/api/v2/properties/bgnow?token="+s.site.PwdNSToken, &properties)
	require.EqualValues(t, 110, properties.BGNow.Mean)
}
