package nscollections

import (
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/data/sql/sqltiming"
	"nighttroop.t1d.nz/models/nightscoutmodels"
	"nighttroop.t1d.nz/server/nightscoutapi/nsquery"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/testutils"
	"nighttroop.t1d.nz/utils/types"
)

// An app's settings are kept once however often they are sent, by the SHA-256 of the app and the settings, with when
// they were first and last seen
func TestRecordLoopSettings(t *testing.T) {
	_, _, site := testutils.NewControlDBWithSite(t)
	q, ctx := site.SiteDB.Queries(), t.Context()
	settings := func(maxBolus float64) *nightscoutmodels.LoopSettings {
		return &nightscoutmodels.LoopSettings{MaximumBolus: ptr(types.FlexibleFloat64(maxBolus))}
	}
	record := func(app string, s any, at int64) *string {
		id, err := recordLoopSettings(q, ctx, app, fromProfile, s, at, ptr("phone"))
		require.NoError(t, err)
		return id
	}
	get := func(id *string) *sitedb.LoopSetting {
		row, err := q.GetLoopSettings(ctx, sitedb.GetLoopSettingsParams{ID: *id})
		require.NoError(t, err)
		return row
	}

	first := record(loopApp, settings(5), 2000)
	require.Len(t, *first, 64)
	require.Equal(t, loopSettingsID(loopApp, `{"maximumBolus":5}`), *first)

	// The same settings again, later and from a backfill earlier, are the same row, seen over both times
	require.Equal(t, first, record(loopApp, settings(5), 3000))
	require.Equal(t, first, record(loopApp, settings(5), 1000))
	row := get(first)
	require.Equal(t, int64(1000), row.FirstSeenAt)
	require.Equal(t, int64(3000), row.LastSeenAt)
	require.Equal(t, "loop", row.App)
	require.Equal(t, "profile", row.Source)
	require.Equal(t, ptr("phone"), row.CreatedByDeviceName)
	require.JSONEq(t, `{"maximumBolus":5}`, row.SettingsJson)

	// Changed settings are another row, and changing back is the first again
	changed := record(loopApp, settings(6), 4000)
	require.NotEqual(t, first, changed)
	require.Equal(t, first, record(loopApp, settings(5), 5000))
	require.Equal(t, int64(5000), get(first).LastSeenAt)

	// The same settings from another app are its own
	require.NotEqual(t, first, record(trioApp, settings(5), 2000))

	// Empty settings, as AAPS sends in most statuses, none at all, and settings too large to keep have no row
	require.Nil(t, record(aapsApp, map[string]any{}, 1000))
	require.Nil(t, record(loopApp, (*nightscoutmodels.LoopSettings)(nil), 1000))
	require.Nil(t, record(loopApp, &nightscoutmodels.LoopSettings{}, 1000))
	require.Nil(t, record(aapsApp, map[string]string{"big": strings.Repeat("x", loopSettingsLimit)}, 1000))
	rows, err := q.SearchLoopSettings(ctx, sitedb.SearchLoopSettingsParams{Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 3)
}

// Loop's and Trio's device tokens, which push to the phone, are not kept in loop_settings: settings are kept without
// theirs, so a new token is not a new set
func TestLoopSettingsAreKeptWithoutDeviceTokens(t *testing.T) {
	_, _, site := testutils.NewControlDBWithSite(t)
	q, ctx := site.SiteDB.Queries(), t.Context()
	tokens := func() []string {
		rows, err := q.SearchLoopSettings(ctx, sitedb.SearchLoopSettingsParams{Limit: 10})
		require.NoError(t, err)
		kept := []string{}
		for _, row := range rows {
			kept = append(kept, row.SettingsJson)
		}
		return kept
	}
	loop := func(token string) *nightscoutmodels.LoopSettings {
		return &nightscoutmodels.LoopSettings{MaximumBolus: ptr(types.FlexibleFloat64(5)), DeviceToken: ptr(types.ShortString(token)),
			BundleIdentifier: ptr(types.ShortString("com.X.loopkit.Loop"))}
	}
	first, err := recordLoopSettings(q, ctx, loopApp, fromProfile, loop("aaaa"), 1000, nil)
	require.NoError(t, err)
	again, err := recordLoopSettings(q, ctx, loopApp, fromProfile, loop("bbbb"), 2000, nil)
	require.NoError(t, err)
	require.Equal(t, first, again, "a new token is not a new set of settings")
	trio, err := recordLoopSettings(q, ctx, trioApp, fromProfile, &nightscoutmodels.RemoteSettings{DeviceToken: ptr(types.ShortString("cccc")),
		BundleIdentifier: ptr(types.ShortString("org.nightscout.X.trio"))}, 1000, nil)
	require.NoError(t, err)
	require.NotNil(t, trio)
	for _, kept := range tokens() {
		require.NotContains(t, kept, "deviceToken")
		require.Contains(t, kept, "bundleIdentifier")
	}
	// Settings of only a token are none
	none, err := recordLoopSettings(q, ctx, trioApp, fromProfile, map[string]string{"deviceToken": "dddd"}, 1000, nil)
	require.NoError(t, err)
	require.Nil(t, none)

}

// A device status is read back with the configuration it refers to, and without it once that is deleted, as the
// report is kept
func TestDeviceStatusConfigurationFromLoopSettings(t *testing.T) {
	_, _, site := testutils.NewControlDBWithSite(t)
	q, ctx := site.SiteDB.Queries(), t.Context()
	siteContext := &httputils.SiteContext{SiteDB: site.SiteDB}
	var status nightscoutmodels.DeviceStatus
	require.NoError(t, json.Unmarshal([]byte(`{"device":"openaps://phone","configuration":{"aps":"SMB","insulin":2}}`), &status))

	report, err := DeviceStatusCollection{}.CreateModel(q, ctx, status, nightscoutmodels.ConverterContext{IdentityName: "aaps"}, nil)
	require.NoError(t, err)
	require.NotNil(t, report.ConfigurationID)
	require.JSONEq(t, `{"aps":"SMB","insulin":2}`, string(*DBToNightscoutDeviceStatus(report, siteContext).ConfigurationRaw))

	_, err = q.DeleteLoopSettings(ctx, sitedb.DeleteLoopSettingsParams{ID: *report.ConfigurationID})
	require.NoError(t, err)
	report, err = q.GetDeviceReport(ctx, sitedb.GetDeviceReportParams{ID: report.ID})
	require.NoError(t, err)
	require.Nil(t, DBToNightscoutDeviceStatus(report, siteContext).ConfigurationRaw)
}

// AAPS's configuration is kept, and read back, up to loopSettingsLimit, which is what its column takes: one over 8192
// bytes, the limit before, and one at the limit. One byte more is not kept: its device status is, and is read back
// without it. The column takes no more than the code keeps.
func TestLoopSettingsAreKeptUpToTheirLimit(t *testing.T) {
	siteContext, q := mergeSite(t, consts.UnitsMGDL)
	ctx, statuses := t.Context(), NewDeviceStatusCollection()
	limit, ok := sitedb.ColumnLimitOf("loop_settings", "SettingsJson")
	require.True(t, ok)
	require.Equal(t, loopSettingsLimit, limit.MaxLength)
	// A configuration of a number of bytes
	of := func(bytes int) string {
		return `{"preferences":"` + strings.Repeat("p", bytes-len(`{"preferences":""}`)) + `"}`
	}
	send := func(bytes int) *sitedb.DeviceReport {
		created, _, httpErr := statuses.Create(ctx, siteContext, decode(t, `{"device":"openaps://AAPS","date":`+strconv.Itoa(bytes)+`,"configuration":`+of(bytes)+`}`))
		require.Nil(t, httpErr, bytes)
		report, err := q.GetDeviceReport(ctx, sitedb.GetDeviceReportParams{ID: created.Identifier()})
		require.NoError(t, err)
		return report
	}
	for _, bytes := range []int{8193, 12000, loopSettingsLimit} {
		report := send(bytes)
		require.NotNil(t, report.ConfigurationID, bytes)
		row, err := q.GetLoopSettings(ctx, sitedb.GetLoopSettingsParams{ID: *report.ConfigurationID})
		require.NoError(t, err)
		require.Len(t, row.SettingsJson, bytes)
		require.Equal(t, of(bytes), row.SettingsJson)
		require.Equal(t, of(bytes), string(*DBToNightscoutDeviceStatus(report, siteContext).ConfigurationRaw))
	}
	report := send(loopSettingsLimit + 1)
	require.Nil(t, report.ConfigurationID)
	require.Nil(t, DBToNightscoutDeviceStatus(report, siteContext).ConfigurationRaw)
	rows, err := q.SearchLoopSettings(ctx, sitedb.SearchLoopSettingsParams{Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 3)

	over := sitedb.UpsertLoopSettingsParams{ID: loopSettingsID(aapsApp, of(loopSettingsLimit+1)), App: aapsApp, Source: fromDeviceStatus,
		SettingsJson: of(loopSettingsLimit + 1), SeenAt: 1000}
	require.ErrorContains(t, q.UpsertLoopSettings(ctx, over), "CHECK constraint failed")
}

// A search reads the loop settings its documents refer to once for all of them, as a site's profiles and device
// statuses mostly refer to the same settings: Loop's profiles to Loop's, the careportal's to Loop's newest, and
// AAPS's device statuses to its configuration
func TestSearchReadsLoopSettingsOnce(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	siteDB, model, err := controlDB.GetSite(t.Context(), site.SiteDB.Subdomain)
	require.NoError(t, err)
	// An admin is given device tokens, so Loop's settings are read with its push registration
	siteContext := &httputils.SiteContext{SiteID: model.ID, Config: cfg, ControlDB: controlDB, SiteDB: siteDB, SiteModel: model,
		IdentityModel: &controldb.SiteIdentity{ID: 1, Name: "admin", Role: consts.IdentityRoleAdmin}}
	profiles, statuses := NewProfileCollection(), NewDeviceStatusCollection()
	store := `"defaultProfile":"Default","store":{"Default":{"dia":6,"units":"mg/dL","timezone":"UTC","basal":[{"time":"00:00","timeAsSeconds":0,"value":0.7}]}}`
	date := time.Now().Add(-time.Hour).UnixMilli()
	create := func(collection CollectionStore, body string, i int) {
		data := decode(t, body)
		data["date"] = float64(date + int64(i)*1000)
		_, _, httpErr := collection.Create(t.Context(), siteContext, data)
		require.Nil(t, httpErr)
	}
	for i := range 5 {
		create(profiles, `{`+store+`,"enteredBy":"Loop","loopSettings":{"maximumBolus":10}}`, i)
		create(profiles, `{`+store+`,"enteredBy":"careportal"}`, 5+i)
		create(statuses, `{"device":"openaps://AAPS","configuration":{"aps":"SMB","insulin":2}}`, i)
	}
	sqltiming.SetSamplePercent(100)
	t.Cleanup(func() { sqltiming.SetSamplePercent(0) })
	reads := func() (count int64) {
		for _, query := range sqltiming.Slowest(math.MaxInt) {
			if slices.Contains([]string{"GetLoopSettings", "SearchLoopSettings", "NewestPushRegistrationForApp"}, query.Query) {
				count += query.Count
			}
		}
		return count
	}
	for _, search := range []struct {
		collection CollectionStore
		field      string
		documents  int
		reads      int64
	}{{profiles, "loopSettings", 10, 4}, {statuses, "configuration", 5, 1}} {
		before := reads()
		documents, httpErr := search.collection.Search(t.Context(), siteContext, nsquery.Query{Limit: 10, CountGiven: true})
		require.Nil(t, httpErr)
		require.Equal(t, search.reads, reads()-before, search.field)
		require.Len(t, documents, search.documents)
		for _, document := range documents {
			require.NotNil(t, document.Fields(false)[search.field], search.field)
		}
	}
}
