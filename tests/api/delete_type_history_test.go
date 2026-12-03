package api_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/server"
	"nighttroop.t1d.nz/utils/testutils"
)

// AAPS pages its history of entries 500 at a time, each from the ETag, the newest srvModified it got, and stops when
// the ETag does not move (docs/clients/aaps.md). A delete by type of more than 500 entries must not put them all in one
// millisecond: AAPS then gets the same 500 on each page, at each sync, and never a reading made after them.
func TestAAPSHistoryPagesPastADeleteByType(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	router := server.GetMainHandler(controlDB, cfg)
	do := func(method, path string, body any) (int, []byte, string) {
		b, _ := json.Marshal(body)
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		req := httptest.NewRequest(method, "http://"+site.SiteDB.Subdomain+".ns.localhost"+path+sep+"token="+site.PwdNSToken, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)
		return rr.Code, rr.Body.Bytes(), rr.Header().Get("ETag")
	}
	now := time.Now()
	for batch := range 6 {
		var entries []map[string]any
		for i := range 100 {
			entries = append(entries, map[string]any{"type": "sgv", "sgv": 100, "date": now.Add(-time.Duration(batch*100+i) * 5 * time.Minute).UnixMilli()})
		}
		code, body, _ := do("POST", "/api/v1/entries", entries)
		require.Equal(t, http.StatusOK, code, "%s", body)
	}
	time.Sleep(2 * time.Millisecond)
	since := time.Now().UnixMilli()

	code, body, _ := do("DELETE", "/api/v1/entries/sgv", nil)
	require.Equal(t, http.StatusOK, code, "%s", body)
	require.JSONEq(t, `{"acknowledged": true, "deletedCount": 600}`, string(body))
	code, body, _ = do("POST", "/api/v3/entries", map[string]any{"type": "sgv", "sgv": 150, "date": now.Add(time.Minute).UnixMilli(), "app": "AAPS"})
	require.Equal(t, http.StatusCreated, code, "%s", body)
	var created struct {
		Identifier string `json:"identifier"`
	}
	require.NoError(t, json.Unmarshal(body, &created))

	// Each deleted entry comes once or more with isValid false, then the new reading, in at most 3 pages
	deleted, got := map[string]bool{}, map[string]bool{}
	for range 3 {
		code, body, etag := do("GET", fmt.Sprintf("/api/v3/entries/history/%d?limit=500", since), nil)
		require.Equal(t, http.StatusOK, code, "%s", body)
		var page struct {
			Result []struct {
				Identifier string `json:"identifier"`
				IsValid    bool   `json:"isValid"`
			} `json:"result"`
		}
		require.NoError(t, json.Unmarshal(body, &page))
		for _, entry := range page.Result {
			got[entry.Identifier] = true
			if !entry.IsValid {
				deleted[entry.Identifier] = true
			}
		}
		next := since
		_, err := fmt.Sscanf(etag, `W/"%d"`, &next)
		require.NoError(t, err)
		if next == since {
			break
		}
		since = next
	}
	require.Equal(t, 600, len(deleted), "the deleted entries got")
	require.True(t, got[created.Identifier], "the reading made after the delete")
}
