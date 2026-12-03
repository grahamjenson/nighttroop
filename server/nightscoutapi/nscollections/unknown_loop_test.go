package nscollections

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/models/nightscoutmodels"
	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/server/nightscoutapi/nsapi/nsv2"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/push"
	"nighttroop.t1d.nz/utils/security"
	"nighttroop.t1d.nz/utils/testutils"
)

// The site DB takes any loop app and source, so the code is what stops one it does not know. Settings are not kept
// with one: not by the one function that writes them. And a row that has one all the same, as one a later version of
// the server wrote, is read as settings with no device token and no glucose, as AAPS's are.
func TestLoopSettingsOfAnAppTheCodeDoesNotKnow(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	q, ctx, siteID := site.SiteDB.Queries(), t.Context(), site.SiteDB.Subdomain
	settings := map[string]any{"bundleIdentifier": "org.omnia.app", "target": 100}

	_, err := recordLoopSettings(q, ctx, "omnia", fromProfile, settings, 1000, nil)
	require.ErrorContains(t, err, `unknown app "omnia"`)
	_, err = recordLoopSettings(q, ctx, loopApp, "treatment", settings, 1000, nil)
	require.ErrorContains(t, err, `source "treatment"`)
	rows, err := q.SearchLoopSettings(ctx, sitedb.SearchLoopSettingsParams{Limit: 10})
	require.NoError(t, err)
	require.Empty(t, rows, "no settings were stored")
	for _, app := range consts.LoopApps {
		for _, source := range consts.LoopSettingsSources {
			id, err := recordLoopSettings(q, ctx, app, source, settings, 1000, nil)
			require.NoError(t, err, app+" "+source)
			require.NotNil(t, id)
		}
	}

	// A row with the app, written past it, and a push registration of the app with its bundle, as Loop's has
	kept, _ := json.Marshal(settings)
	id := loopSettingsID("omnia", string(kept))
	require.NoError(t, q.UpsertLoopSettings(ctx, sitedb.UpsertLoopSettingsParams{ID: id, App: "omnia", Source: "treatment", SettingsJson: string(kept), SeenAt: 2000}))
	require.Error(t, q.UpsertLoopSettings(ctx, sitedb.UpsertLoopSettingsParams{ID: strings.Repeat("a", 64), App: strings.Repeat("a", 33), Source: fromProfile, SettingsJson: "{}", SeenAt: 1}))
	require.Error(t, q.UpsertLoopSettings(ctx, sitedb.UpsertLoopSettingsParams{ID: strings.Repeat("b", 64), App: loopApp, Source: "", SettingsJson: "{}", SeenAt: 1}))
	admin, err := controlDB.Queries.GetSiteIdentity(ctx, controldb.GetSiteIdentityParams{SiteID: siteID, Name: consts.FIRST_ADMIN_NAME})
	require.NoError(t, err)
	tokenEnc, err := cfg.Security.EncryptFor(security.PurposePushToken, siteID, "abcd")
	require.NoError(t, err)
	for _, app := range []string{"omnia", loopApp} {
		_, err = controlDB.Queries.UpsertPushRegistration(ctx, controldb.UpsertPushRegistrationParams{SiteID: siteID, IdentityID: admin.ID,
			App: consts.PushApp(app), Provider: consts.PushProviderAPNs, BundleID: "org.omnia.app", Production: true, TokenEnc: tokenEnc, TokenHash: push.TokenHash(app)})
		require.NoError(t, err)
	}
	siteContext := &httputils.SiteContext{Config: cfg, ControlDB: controlDB, SiteDB: site.SiteDB, SiteID: siteID, IdentityModel: admin}
	require.Contains(t, string(withDeviceToken(ctx, siteContext, loopApp, kept)), `"deviceToken":"abcd"`, "Loop's settings are given its token")
	require.NotContains(t, string(loopSettingsJSON(ctx, siteContext, &id)), "deviceToken")

	// Its numbers are shown as they were sent, not as glucose
	changes := sitemodels.LoopSettingsChanges("omnia", json.RawMessage(`{"target":100}`), json.RawMessage(`{"target":110}`), new(consts.UnitsMMOLL))
	require.Len(t, changes, 1)
	require.Equal(t, []string{"100", "110"}, []string{*changes[0].Old, *changes[0].New})
}

// The site DB takes any loop name, so the code is what keeps to those it knows: a device status is kept with openaps
// or loop, whatever else it is sent with, and one stored with another name, as one a later version of the server
// wrote, is given back with no loop status and no loop's name
func TestADeviceStatusOfALoopTheCodeDoesNotKnow(t *testing.T) {
	_, _, site := testutils.NewControlDBWithSite(t)
	q, ctx := site.SiteDB.Queries(), t.Context()
	for sent, name := range map[string]*string{
		`{"device":"a","openaps":{"iob":{"iob":1}}}`: ptr("openaps"),
		`{"device":"b","loop":{"iob":{"iob":1}}}`:    ptr("loop"),
		`{"device":"c","omnia":{"iob":{"iob":1}}}`:   nil,
		`{"device":"d","uploader":{"battery":50}}`:   nil,
	} {
		var status nightscoutmodels.DeviceStatus
		require.NoError(t, json.Unmarshal([]byte(sent), &status))
		report, err := DeviceStatusCollection{}.CreateModel(q, ctx, status, nightscoutmodels.ConverterContext{IdentityName: "phone"}, nil)
		require.NoError(t, err)
		require.Equal(t, name, report.LoopName, sent)
		if name != nil {
			require.Contains(t, consts.LoopNames, *name)
		}
	}

	report, err := q.CreateDeviceReport(ctx, sitedb.CreateDeviceReportParams{ID: "later", LoopName: ptr("omnia"), LoopIob: ptr(1.5),
		LoopStatusJson: ptr(`{"iob":{"iob":1.5}}`), CreatedByIdentityName: "phone"})
	require.NoError(t, err)
	given := DBToNightscoutDeviceStatus(report, &httputils.SiteContext{SiteDB: site.SiteDB})
	require.Nil(t, given.OpenAPSRaw)
	require.Nil(t, given.LoopRaw)
	require.Nil(t, nsv2.GetSource(report).Source)
	_, err = q.CreateDeviceReport(ctx, sitedb.CreateDeviceReportParams{ID: "long", LoopName: ptr(strings.Repeat("l", 33)), CreatedByIdentityName: "phone"})
	require.Error(t, err)
}
