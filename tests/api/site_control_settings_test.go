package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/logsdb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/server"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/testutils"
)

// controlSettingsSites is a server with two sites, to check that what is set for one is not the other's
type controlSettingsSites struct {
	t         *testing.T
	cfg       *config.ServerConfig
	controlDB *db.ControlDB
	router    http.Handler
	site      *db.SiteCreateResult
	other     *db.SiteCreateResult
}

func newControlSettingsSites(t *testing.T) *controlSettingsSites {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	other, err := controlDB.CreateSite(t.Context())
	require.NoError(t, err)
	_, err = controlDB.CreateControlIdentity(t.Context(), "reader", consts.ControlRoleRead, nil)
	require.NoError(t, err)
	time.Sleep(2 * time.Millisecond) // a JWT issued in the millisecond its credentials were made is refused
	return &controlSettingsSites{t: t, cfg: cfg, controlDB: controlDB, router: server.GetMainHandler(controlDB, cfg), site: site, other: other}
}

// call is the status and body of a request with a bearer token, its body sent as contentType, answered as accept
func (s *controlSettingsSites) call(method, address, token, contentType, body, accept string) (int, string) {
	req := httptest.NewRequest(method, address, strings.NewReader(body))
	req.Header.Set("Accept", accept)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rr := httptest.NewRecorder()
	s.router.ServeHTTP(rr, req)
	return rr.Code, rr.Body.String()
}

// control is a control identity's JSON request to the control site
func (s *controlSettingsSites) control(name string, role consts.ControlRole, method, path, body string) (int, string) {
	token, _, err := s.cfg.Security.GenerateControlJWTToken(name, string(role), 0)
	require.NoError(s.t, err)
	return s.call(method, "http://control.localhost"+path, token, "application/json", body, "application/json")
}

// admin is the control admin's JSON request
func (s *controlSettingsSites) admin(method, path, body string) (int, string) {
	return s.control(consts.FIRST_ADMIN_NAME, consts.ControlRoleAdmin, method, path, body)
}

// signIn is a token of the site's admin
func (s *controlSettingsSites) signIn(site *db.SiteCreateResult) string {
	status, body := s.call(http.MethodPost, "http://"+site.SiteDB.Subdomain+".localhost/login", "", "application/json",
		`{"name": "admin", "password": "`+site.AdminPassword+`", "totp": "123123"}`, "application/json")
	require.Equal(s.t, http.StatusOK, status, body)
	var signedIn struct{ Token string }
	require.NoError(s.t, json.Unmarshal([]byte(body), &signedIn))
	return signedIn.Token
}

// stored is the site's control settings as its row holds them
func (s *controlSettingsSites) stored(site *db.SiteCreateResult) string {
	row, err := s.controlDB.Queries.GetSiteInAnyState(s.t.Context(), controldb.GetSiteInAnyStateParams{ID: site.SiteDB.Subdomain})
	require.NoError(s.t, err)
	return row.ControlSettingsJson
}

// usage is the site's storage as its admin reads it: its DB size limit and its hot days
func (s *controlSettingsSites) usage(site *db.SiteCreateResult, token string) (int64, int) {
	status, body := s.call(http.MethodGet, "http://"+site.SiteDB.Subdomain+".localhost/usage", token, "", "", "application/json")
	require.Equal(s.t, http.StatusOK, status, body)
	var usage struct {
		Result struct {
			LimitKB          int64 `json:"limit_kb"`
			RetentionHotDays int   `json:"retention_hot_days"`
		}
	}
	require.NoError(s.t, json.Unmarshal([]byte(body), &usage), body)
	return usage.Result.LimitKB, usage.Result.RetentionHotDays
}

// A control admin sets a site's control settings, its DB size limit and its hot days, and clears them to the server's
// defaults again. The site's admin reads them and cannot change them, by any of the site's settings routes. A read
// only control identity cannot change them, a value outside its bounds changes nothing, each change is an event of the
// site, and nothing of it reaches another site.
func TestControlAdminSetsASitesControlSettings(t *testing.T) {
	s := newControlSettingsSites(t)
	id, otherID := s.site.SiteDB.Subdomain, s.other.SiteDB.Subdomain
	token, otherToken := s.signIn(s.site), s.signIn(s.other)
	type siteResult struct {
		Result struct {
			ID              string                    `json:"id"`
			MaxDbSizeKb     int64                     `json:"max_db_size_kb"`
			ControlSettings controldb.ControlSettings `json:"control_settings"`
		}
	}
	read := func(siteID string) siteResult {
		status, body := s.control("reader", consts.ControlRoleRead, http.MethodGet, "/sites/"+siteID, "")
		require.Equal(t, http.StatusOK, status, body)
		var site siteResult
		require.NoError(t, json.Unmarshal([]byte(body), &site), body)
		return site
	}

	// A new site has none set: the server's defaults, which its admin reads on its Usage page
	require.Equal(t, `{}`, s.stored(s.site))
	site := read(id)
	require.Equal(t, int64(20480), site.Result.MaxDbSizeKb)
	require.Equal(t, controldb.ControlSettings{}, site.Result.ControlSettings)
	limitKB, hotDays := s.usage(s.site, token)
	require.Equal(t, []any{int64(20480), s.cfg.RetentionHotDays}, []any{limitKB, hotDays})

	// The admin sets both. The answer is the site, with what is set and the limit in effect.
	status, body := s.admin(http.MethodPost, "/sites/"+id+"/control-settings", `{"max_db_size_kb": 40960, "retention_hot_days": 7}`)
	require.Equal(t, http.StatusOK, status, body)
	require.NoError(t, json.Unmarshal([]byte(body), &site), body)
	require.Equal(t, id, site.Result.ID)
	require.Equal(t, int64(40960), site.Result.MaxDbSizeKb)
	require.Equal(t, controldb.ControlSettings{MaxDbSizeKb: new(int64(40960)), RetentionHotDays: new(7)}, site.Result.ControlSettings)
	require.Equal(t, `{"max_db_size_kb":40960,"retention_hot_days":7}`, s.stored(s.site))
	require.Equal(t, site, read(id), "a read only identity reads the same")
	limitKB, hotDays = s.usage(s.site, token)
	require.Equal(t, []any{int64(40960), 7}, []any{limitKB, hotDays})
	// The other site has none of it
	require.Equal(t, `{}`, s.stored(s.other))
	require.Equal(t, controldb.ControlSettings{}, read(otherID).Result.ControlSettings)
	limitKB, hotDays = s.usage(s.other, otherToken)
	require.Equal(t, []any{int64(20480), s.cfg.RetentionHotDays}, []any{limitKB, hotDays})

	// What is refused changes nothing
	set := s.stored(s.site)
	for _, refused := range []struct {
		why, body string
		role      consts.ControlRole
		name      string
		status    int
		message   string
	}{
		{"a read only identity", `{"max_db_size_kb": 1024, "retention_hot_days": 3}`, consts.ControlRoleRead, "reader", http.StatusForbidden, ""},
		{"fewer hot days than the least", `{"max_db_size_kb": 40960, "retention_hot_days": 2}`, consts.ControlRoleAdmin, consts.FIRST_ADMIN_NAME, http.StatusBadRequest, "a site's hot days are from 3 to 3650"},
		{"more hot days than the most", `{"retention_hot_days": 3651}`, consts.ControlRoleAdmin, consts.FIRST_ADMIN_NAME, http.StatusBadRequest, "a site's hot days are from 3 to 3650"},
		{"a limit under 1 MB", `{"max_db_size_kb": 1023, "retention_hot_days": 7}`, consts.ControlRoleAdmin, consts.FIRST_ADMIN_NAME, http.StatusBadRequest, "a site's DB size limit is from 1 to 1024 MB"},
		{"a limit over 1 GB", `{"max_db_size_kb": 1048577}`, consts.ControlRoleAdmin, consts.FIRST_ADMIN_NAME, http.StatusBadRequest, "a site's DB size limit is from 1 to 1024 MB"},
		{"a limit below nothing", `{"max_db_size_kb": -1}`, consts.ControlRoleAdmin, consts.FIRST_ADMIN_NAME, http.StatusBadRequest, "a site's DB size limit is from 1 to 1024 MB"},
		{"fewer workflow records than the least", `{"max_workflow_records": 99}`, consts.ControlRoleAdmin, consts.FIRST_ADMIN_NAME, http.StatusBadRequest, "a site's workflow records are from 100 to 100000"},
		{"more workflow records than the most", `{"retention_hot_days": 7, "max_workflow_records": 100001}`, consts.ControlRoleAdmin, consts.FIRST_ADMIN_NAME, http.StatusBadRequest, "a site's workflow records are from 100 to 100000"},
		{"workflow records below nothing", `{"max_workflow_records": -1}`, consts.ControlRoleAdmin, consts.FIRST_ADMIN_NAME, http.StatusBadRequest, "a site's workflow records are from 100 to 100000"},
		{"words for a number", `{"retention_hot_days": "many"}`, consts.ControlRoleAdmin, consts.FIRST_ADMIN_NAME, http.StatusBadRequest, ""},
		{"no body", ``, consts.ControlRoleAdmin, consts.FIRST_ADMIN_NAME, http.StatusBadRequest, ""},
	} {
		status, body := s.control(refused.name, refused.role, http.MethodPost, "/sites/"+id+"/control-settings", refused.body)
		require.Equal(t, refused.status, status, "%s: %s", refused.why, body)
		require.Contains(t, body, refused.message, refused.why)
		require.Equal(t, set, s.stored(s.site), refused.why)
		// and neither does asking to confirm it
		status, body = s.control(refused.name, refused.role, http.MethodPost, "/sites/"+id+"/control-settings/confirm", refused.body)
		require.Equal(t, refused.status, status, "confirm %s: %s", refused.why, body)
	}
	status, body = s.admin(http.MethodPost, "/sites/nosuchsi/control-settings", `{"retention_hot_days": 7}`)
	require.Equal(t, http.StatusNotFound, status, body)
	// Asking to confirm what is allowed changes nothing either
	status, body = s.admin(http.MethodPost, "/sites/"+id+"/control-settings/confirm", `{"max_db_size_kb": 1024, "retention_hot_days": 3}`)
	require.Equal(t, http.StatusOK, status, body)
	require.Equal(t, set, s.stored(s.site))

	// No route of the site sets them: not the control site's route at the site's address, and not the site's own
	// settings, an identity's, or the Nightscout API's, whatever names are sent
	names := `"control_settings_json": "{\"max_db_size_kb\":1048576}", "control_settings": {"max_db_size_kb": 1048576, "retention_hot_days": 3650},
		"max_db_size_kb": 1048576, "max_db_size_mb": 1024, "max_db_size_kb_limit": 1048576, "limit_kb": 1048576, "retention_hot_days": 3650`
	form := url.Values{"timezone": {"Pacific/Auckland"}, "control_settings_json": {`{"max_db_size_kb":1048576}`}, "max_db_size_kb": {"1048576"},
		"max_db_size_mb": {"1024"}, "retention_hot_days": {"3650"}, "control_settings.retention_hot_days": {"3650"}}.Encode()
	host := "http://" + id + ".localhost"
	for _, attempt := range []struct {
		what, method, address, contentType, body string
		token                                    string
		status                                   int
	}{
		{"the control route at the site", http.MethodPost, host + "/sites/" + id + "/control-settings", "application/json", `{"retention_hot_days": 3650}`, token, http.StatusNotFound},
		{"the control route at the site, no site in it", http.MethodPost, host + "/control-settings", "application/json", `{"retention_hot_days": 3650}`, token, http.StatusNotFound},
		{"the site's settings, as JSON", http.MethodPost, host + "/settings/site", "application/json", `{"timezone": "Pacific/Auckland", ` + names + `}`, token, http.StatusOK},
		{"the site's settings, as a form", http.MethodPost, host + "/settings/site", "application/x-www-form-urlencoded", form, token, http.StatusOK},
		{"an identity's settings", http.MethodPost, host + "/settings/identity", "application/json", `{"timezone": "Pacific/Auckland", ` + names + `}`, token, http.StatusOK},
		{"the site's usage", http.MethodPost, host + "/usage", "application/json", `{` + names + `}`, token, http.StatusMethodNotAllowed},
		{"the Nightscout API's settings", http.MethodPatch, "http://" + id + ".ns.localhost/api/v3/settings/site?token=" + s.site.PwdNSToken, "application/json", `{` + names + `}`, "", 0},
		{"the Nightscout API's settings, made", http.MethodPost, "http://" + id + ".ns.localhost/api/v3/settings?token=" + s.site.PwdNSToken, "application/json", `{"identifier": "control", ` + names + `}`, "", 0},
	} {
		status, body := s.call(attempt.method, attempt.address, attempt.token, attempt.contentType, attempt.body, "application/json")
		if attempt.status != 0 {
			require.Equal(t, attempt.status, status, "%s: %s", attempt.what, body)
		}
		require.Equal(t, set, s.stored(s.site), attempt.what)
		limitKB, hotDays = s.usage(s.site, token)
		require.Equal(t, []any{int64(40960), 7}, []any{limitKB, hotDays}, attempt.what)
	}
	row, err := s.controlDB.Queries.GetSite(t.Context(), controldb.GetSiteParams{ID: id})
	require.NoError(t, err)
	require.Contains(t, row.SettingsJson, "Pacific/Auckland", "the site's own settings were saved")
	require.NotContains(t, row.SettingsJson, "1048576")
	require.NotContains(t, row.SettingsJson, "3650")

	// One is cleared by sending it as null, or not at all: the limit is the default again, the hot days stay
	status, body = s.admin(http.MethodPost, "/sites/"+id+"/control-settings", `{"max_db_size_kb": null, "retention_hot_days": 7}`)
	require.Equal(t, http.StatusOK, status, body)
	require.Equal(t, `{"retention_hot_days":7}`, s.stored(s.site))
	limitKB, hotDays = s.usage(s.site, token)
	require.Equal(t, []any{int64(20480), 7}, []any{limitKB, hotDays})
	// The page's form has the limit in MB, and an empty box is not set
	token2, _, err := s.cfg.Security.GenerateControlJWTToken(consts.FIRST_ADMIN_NAME, string(consts.ControlRoleAdmin), 0)
	require.NoError(t, err)
	status, body = s.call(http.MethodPost, "http://control.localhost/sites/"+id+"/control-settings", token2, "application/x-www-form-urlencoded",
		url.Values{"max_db_size_mb": {"1.5"}, "retention_hot_days": {""}}.Encode(), "application/json")
	require.Equal(t, http.StatusOK, status, body)
	require.Equal(t, `{"max_db_size_kb":1536,"retention_cold_before":`+fmt.Sprint(time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -6).UnixMilli())+`}`, s.stored(s.site),
		"more hot days than the 7 before: the days whose rows may be deleted stay cold days")

	// Each change is an event of the site, with who changed it and the settings before and after
	events, err := s.controlDB.Logs.Queries.SearchEvents(t.Context(), logsdb.SearchEventsParams{Type: new("site_control_settings_changed"), Limit: 10})
	require.NoError(t, err)
	require.Len(t, events, 3)
	for _, event := range events {
		require.Equal(t, id, *event.SiteID)
	}
	var first, last struct{ By, From, To string }
	require.NoError(t, json.Unmarshal([]byte(*events[2].Attributes), &first))
	require.NoError(t, json.Unmarshal([]byte(*events[0].Attributes), &last))
	require.Equal(t, []string{"admin", `{}`, `{"max_db_size_kb":40960,"retention_hot_days":7}`}, []string{first.By, first.From, first.To})
	require.Equal(t, []string{"admin", `{"retention_hot_days":7}`, s.stored(s.site)}, []string{last.By, last.From, last.To})
	require.Equal(t, `{}`, s.stored(s.other))
}

// A control admin sets how many records each workflow of a site keeps, by the API and by the page's form, and clears
// it to the default. The site's admin reads it on Usage. The question before a lower number says that it deletes the
// oldest alarm history and cannot be undone, and before a higher number that nothing is deleted. The workflows of the
// site keep what is set from their next step, and another site has none of it.
func TestControlAdminSetsHowManyRecordsASitesWorkflowsKeep(t *testing.T) {
	s := newControlSettingsSites(t)
	id, otherID := s.site.SiteDB.Subdomain, s.other.SiteDB.Subdomain
	token := s.signIn(s.site)
	usage := func() int64 {
		status, body := s.call(http.MethodGet, "http://"+id+".localhost/usage", token, "", "", "application/json")
		require.Equal(t, http.StatusOK, status, body)
		var usage struct {
			Result struct {
				MaxWorkflowRecords int64 `json:"max_workflow_records"`
			}
		}
		require.NoError(t, json.Unmarshal([]byte(body), &usage), body)
		return usage.Result.MaxWorkflowRecords
	}
	kept := func(siteID string) int64 {
		most, err := s.controlDB.MaxWorkflowRecords(t.Context(), siteID)
		require.NoError(t, err)
		return most
	}
	require.Equal(t, int64(10_000), usage())
	require.Equal(t, int64(10_000), kept(id))

	status, body := s.admin(http.MethodPost, "/sites/"+id+"/control-settings", `{"max_workflow_records": 500}`)
	require.Equal(t, http.StatusOK, status, body)
	require.Contains(t, body, `"max_workflow_records":500`)
	require.Equal(t, `{"max_workflow_records":500}`, s.stored(s.site))
	require.Equal(t, int64(500), usage())
	require.Equal(t, int64(500), kept(id), "the next step of each of its workflows keeps what is set")
	require.Equal(t, int64(10_000), kept(otherID))
	require.Equal(t, `{}`, s.stored(s.other))

	control, _, err := s.cfg.Security.GenerateControlJWTToken(consts.FIRST_ADMIN_NAME, string(consts.ControlRoleAdmin), 0)
	require.NoError(t, err)
	form := func(path string, records string) string {
		status, body := s.call(http.MethodPost, "http://control.localhost/sites/"+id+path, control, "application/x-www-form-urlencoded",
			url.Values{"max_db_size_mb": {""}, "retention_hot_days": {""}, "max_workflow_records": {records}}.Encode(), "text/html")
		require.Equal(t, http.StatusOK, status, body)
		return body
	}
	asked := form("/control-settings/confirm", "100")
	require.Contains(t, asked, "Workflow records: 500 to 100. Each workflow of this site keeps only its 100 newest records. The server deletes the older records, at most 100 each time the workflow moves. "+
		"They are the oldest alarm history of an alarm that stays active for a long time. This cannot be undone: a higher number later does not bring them back.")
	require.Contains(t, asked, `name="max_workflow_records" value="100"`)
	asked = form("/control-settings/confirm", "20000")
	require.Contains(t, asked, "Workflow records: 500 to 20,000. Each workflow of this site keeps more records, so the server&#39;s workflow DB grows. No record is deleted, and records already deleted do not come back.")
	require.NotContains(t, asked, "cannot be undone")
	require.Equal(t, int64(500), kept(id), "asking changes nothing")

	form("/control-settings", "100")
	require.Equal(t, `{"max_workflow_records":100}`, s.stored(s.site))
	require.Equal(t, []int64{100, 100}, []int64{usage(), kept(id)})
	// An empty box is the default again
	require.Contains(t, form("/control-settings/confirm", ""), "Workflow records: 100 to 10,000.")
	form("/control-settings", "")
	require.Equal(t, `{}`, s.stored(s.site))
	require.Equal(t, []int64{10_000, 10_000}, []int64{usage(), kept(id)})

	events, err := s.controlDB.Logs.Queries.SearchEvents(t.Context(), logsdb.SearchEventsParams{Type: new("site_control_settings_changed"), Limit: 10})
	require.NoError(t, err)
	require.Len(t, events, 3)
	require.Contains(t, *events[1].Attributes, `max_workflow_records`)
}

// A site over its own DB size limit is told so and, far over it, is refused writes, by its own limit: another site of
// the same size, with a higher limit, is not. (Its abuse score is TestAbuseScoreIsByASitesOwnLimit.)
func TestASiteIsOverItsOwnDBSizeLimit(t *testing.T) {
	s := newControlSettingsSites(t)
	id, otherID := s.site.SiteDB.Subdomain, s.other.SiteDB.Subdomain
	// Both DBs are 9 MB. One site's limit becomes 2 MB, the other's 10 MB.
	for _, site := range []*db.SiteCreateResult{s.site, s.other} {
		require.NoError(t, s.controlDB.Queries.UpdateSiteDBSize(t.Context(), controldb.UpdateSiteDBSizeParams{ID: site.SiteDB.Subdomain, EstimatedDbSizeKb: new(int64(9216))}))
	}
	for siteID, limit := range map[string]string{id: "2048", otherID: "10240"} {
		status, body := s.admin(http.MethodPost, "/sites/"+siteID+"/control-settings", `{"max_db_size_kb": `+limit+`}`)
		require.Equal(t, http.StatusOK, status, body)
	}
	// The site's pages say it: nothing more is stored, as it is over 4 times its limit. The other site's say nothing.
	page := func(site *db.SiteCreateResult) string {
		status, body := s.call(http.MethodGet, "http://"+site.SiteDB.Subdomain+".localhost/usage", s.signIn(site), "", "", "text/html")
		require.Equal(t, http.StatusOK, status, body)
		return body
	}
	require.Contains(t, page(s.site), `id="site--banner--storage-full"`)
	other := page(s.other)
	require.NotContains(t, other, `id="site--banner--storage-full"`)
	require.NotContains(t, other, `id="site--banner--over-storage"`)
	require.Contains(t, other, `id="site--banner--near-storage"`, "9 MB is 90% of its 10 MB")
	// A write that adds to the site is refused, and the other site's is stored
	entry := func(site *db.SiteCreateResult) int {
		status, _ := s.call(http.MethodPost, "http://"+site.SiteDB.Subdomain+".ns.localhost/api/v1/entries?token="+site.PwdNSToken, "", "application/json",
			fmt.Sprintf(`[{"type": "sgv", "sgv": 120, "date": %d}]`, time.Now().UnixMilli()), "application/json")
		return status
	}
	require.Equal(t, http.StatusTooManyRequests, entry(s.site))
	require.Equal(t, http.StatusOK, entry(s.other))
	// A lower limit still, under the site's size, is asked about on the site's page with what being over a limit does
	token, _, err := s.cfg.Security.GenerateControlJWTToken(consts.FIRST_ADMIN_NAME, string(consts.ControlRoleAdmin), 0)
	require.NoError(t, err)
	status, asked := s.call(http.MethodPost, "http://control.localhost/sites/"+otherID+"/control-settings/confirm", token, "application/x-www-form-urlencoded",
		url.Values{"max_db_size_mb": {"5"}, "retention_hot_days": {""}}.Encode(), "text/html")
	require.Equal(t, http.StatusOK, status, asked)
	require.Contains(t, asked, `hx-post="/sites/`+otherID+`/control-settings"`)
	require.Contains(t, asked, "DB size limit: 10.0 MB to 5.0 MB. The site&#39;s DB is 9.0 MB, so the site is over its limit at once: its pages show a warning, it is marked Over limit here, and its abuse score rises. "+
		"Over 1.5 times the limit the server clears the details of its old device statuses, over 3 times it limits the site&#39;s writes harder, and over 4 times (20.0 MB) it refuses the writes that add data.")
	require.NotContains(t, asked, "Hot days:")
	require.Equal(t, `{"max_db_size_kb":10240}`, s.stored(s.other), "asking changes nothing")

	// At 4 MB the site is over its 2 MB, not far over: its pages warn, and its writes are stored
	require.NoError(t, s.controlDB.Queries.UpdateSiteDBSize(t.Context(), controldb.UpdateSiteDBSizeParams{ID: id, EstimatedDbSizeKb: new(int64(4096))}))
	require.Contains(t, page(s.site), `id="site--banner--over-storage"`)
	require.Equal(t, http.StatusOK, entry(s.site))
}

// A site has its own hot days. The server deletes its rows older than them once their days are packaged, and its
// summaries, its Review page and the Nightscout API still read those days, from its cold days. Another site, with
// the server's hot days, keeps its rows. With fewer hot days and then more again, nothing the site had becomes
// unreadable, and a row written late for a day whose rows are gone is added to that day, not put in its place.
func TestASiteHasItsOwnHotDays(t *testing.T) {
	s := newControlSettingsSites(t)
	settle := db.PackagedSettle
	t.Cleanup(func() { db.PackagedSettle = settle })
	db.PackagedSettle = 0
	ctx, id := t.Context(), s.site.SiteDB.Subdomain
	today := time.Now().UTC().Truncate(24 * time.Hour)
	// 10 days ago, older than 7 hot days and not than the server's 31: an hour of CGM readings and a dose at its end.
	// 2 days ago: three readings.
	old, recent := today.AddDate(0, 0, -10).Add(12*time.Hour), today.AddDate(0, 0, -2).Add(12*time.Hour)
	for _, site := range []*db.SiteCreateResult{s.site, s.other} {
		q := site.SiteDB.Queries()
		for i := range 12 {
			_, err := q.CreateGlucoseReading(ctx, sitedb.CreateGlucoseReadingParams{ID: fmt.Sprint("old", i), Mgdl: float64(100 + i), ReadingType: "sgv", OccurredAt: old.Add(time.Duration(i) * 5 * time.Minute).UnixMilli(), CreatedByIdentityName: "phone"})
			require.NoError(t, err)
		}
		for i := range 3 {
			_, err := q.CreateGlucoseReading(ctx, sitedb.CreateGlucoseReadingParams{ID: fmt.Sprint("recent", i), Mgdl: float64(200 + i), ReadingType: "sgv", OccurredAt: recent.Add(time.Duration(i) * 5 * time.Minute).UnixMilli(), CreatedByIdentityName: "phone"})
			require.NoError(t, err)
		}
		_, err := q.CreateInsulinDose(ctx, sitedb.CreateInsulinDoseParams{ID: "dose", Dose: 2, OccurredAt: old.Add(55 * time.Minute).UnixMilli(), CreatedByIdentityName: "phone"})
		require.NoError(t, err)
	}
	tokens := map[*db.SiteCreateResult]string{s.site: s.signIn(s.site), s.other: s.signIn(s.other)}
	// rows are how many of the site's CGM readings and doses are rows
	rows := func(site *db.SiteCreateResult) []int {
		readings, err := site.SiteDB.Queries().AllGlucoseReadings(ctx, sitedb.AllGlucoseReadingsParams{Limit: 100})
		require.NoError(t, err)
		doses, err := site.SiteDB.Queries().AllInsulinDoses(ctx, sitedb.AllInsulinDosesParams{Limit: 100})
		require.NoError(t, err)
		return []int{len(readings), len(doses)}
	}
	// read is what the site's people and apps read of it: the glucose of each Nightscout entry, the newest first, the
	// dose on its Review page with the glucose when it was given, and the old day's summary
	read := func(site *db.SiteCreateResult) string {
		host := site.SiteDB.Subdomain
		status, body := s.call(http.MethodGet, "http://"+host+".ns.localhost/api/v1/entries.json?count=100&token="+site.PwdNSToken, "", "", "", "application/json")
		require.Equal(t, http.StatusOK, status, body)
		var entries []struct{ Sgv float64 }
		require.NoError(t, json.Unmarshal([]byte(body), &entries), body)
		status, body = s.call(http.MethodGet, "http://"+host+".localhost/data/review", tokens[site], "", "", "application/json")
		require.Equal(t, http.StatusOK, status, body)
		var review struct {
			Result struct {
				Items []struct {
					ID      string
					Units   float64
					Reading float64
				}
			}
		}
		require.NoError(t, json.Unmarshal([]byte(body), &review), body)
		status, body = s.call(http.MethodGet, "http://"+host+".localhost/data/summary-daily/"+old.Format(time.DateOnly), tokens[site], "", "", "application/json")
		require.Equal(t, http.StatusOK, status, body)
		var summary struct {
			Result struct {
				TimeInRange    float64    `json:"time_in_range"`
				TotalDailyDose float64    `json:"total_daily_dose"`
				Glucose        []*float64 `json:"glucose"`
			}
		}
		require.NoError(t, json.Unmarshal([]byte(body), &summary), body)
		glucose := []float64{}
		for _, value := range summary.Result.Glucose {
			if value != nil {
				glucose = append(glucose, *value)
			}
		}
		return fmt.Sprint(entries, review.Result.Items, summary.Result.TimeInRange, summary.Result.TotalDailyDose, glucose)
	}
	packageSites := func() {
		for range 2 {
			for _, site := range []*db.SiteCreateResult{s.site, s.other} {
				_, err := s.controlDB.PackageSite(ctx, site.SiteDB.Subdomain)
				require.NoError(t, err)
			}
		}
	}
	set := func(body string) {
		status, answer := s.admin(http.MethodPost, "/sites/"+id+"/control-settings", body)
		require.Equal(t, http.StatusOK, status, answer)
	}

	// Both sites have the server's 31 hot days: packaged, each keeps every row
	packageSites()
	was := read(s.site)
	require.Contains(t, was, "{dose 2 6.1605}", "the dose is on the Review page, with the glucose then, 111 mg/dL")
	require.Contains(t, was, "] 100 2 [", "the old day's summary: all in range, and the dose")
	require.Equal(t, was, read(s.other))
	require.Equal(t, []int{15, 1}, rows(s.site))

	// The site's hot days become 7. Before it is packaged, it reads the same: the old day from its cold days, each
	// reading once though its row is still there.
	set(`{"retention_hot_days": 7}`)
	require.Equal(t, was, read(s.site))
	// Packaged, its rows of 10 days ago are deleted, and it reads the same. The other site keeps its rows.
	packageSites()
	require.Equal(t, []int{3, 0}, rows(s.site))
	require.Equal(t, []int{15, 1}, rows(s.other))
	require.Equal(t, was, read(s.site))
	require.Equal(t, was, read(s.other))

	// The site's hot days become 31 again, and then the server's default. The rows do not come back, and the old day
	// is still read from its cold days, before and after it is packaged.
	for _, more := range []string{`{"retention_hot_days": 31}`, `{"retention_hot_days": null}`} {
		set(more)
		require.Equal(t, was, read(s.site), more)
		packageSites()
		require.Equal(t, was, read(s.site), more)
		require.Equal(t, []int{3, 0}, rows(s.site), more)
	}
	// A reading written late for the old day, as a backfill does, is added to the day's cold glucose, which keeps the
	// readings whose rows are gone
	_, err := s.site.SiteDB.Queries().CreateGlucoseReading(ctx, sitedb.CreateGlucoseReadingParams{ID: "late", Mgdl: 180, ReadingType: "sgv", OccurredAt: old.Add(2 * time.Hour).UnixMilli(), CreatedByIdentityName: "phone"})
	require.NoError(t, err)
	packageSites()
	var after, again []struct{ Sgv float64 }
	entries := func(into any) {
		status, body := s.call(http.MethodGet, "http://"+id+".ns.localhost/api/v1/entries.json?count=100&token="+s.site.PwdNSToken, "", "", "", "application/json")
		require.Equal(t, http.StatusOK, status, body)
		require.NoError(t, json.Unmarshal([]byte(body), into), body)
	}
	entries(&after)
	require.Len(t, after, 16)
	require.Equal(t, 180.0, after[3].Sgv, "the late reading, after the three of 2 days ago")
	require.Equal(t, 111.0, after[4].Sgv)
	require.Equal(t, 100.0, after[15].Sgv)

	// Fewer again, 3: the rows of 2 days ago stay, as they are in the hot days, and all is read as it was
	set(`{"retention_hot_days": 3}`)
	packageSites()
	entries(&again)
	require.Equal(t, after, again)
	readings, err := s.site.SiteDB.Queries().AllGlucoseReadings(ctx, sitedb.AllGlucoseReadingsParams{Limit: 100})
	require.NoError(t, err)
	require.Len(t, readings, 3)
}
