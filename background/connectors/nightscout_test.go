package connectors

import (
	"bytes"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/clients/nightscout_client"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/logsdb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/server/nightscoutapi/nsquery"
	"nighttroop.t1d.nz/server/nightscoutapi/nsutils"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/security"
	"nighttroop.t1d.nz/utils/testutils"
)

func TestChangedSince(t *testing.T) {
	tests := []struct {
		name     string
		lastRead int64
		modified int64
		changed  bool
	}{
		{"never read", 0, 1000, true},
		{"unchanged", 1000, 1000, false},
		{"modified since", 1000, 2000, true},
		{"modified earlier, as after a restore", 1000, 500, true},
		{"Nightscout does not say", 1000, 0, true},
	}
	for _, test := range tests {
		require.Equal(t, test.changed, changedSince(test.lastRead, test.modified), test.name)
	}
}

func TestNightscoutConnectorRemembersWhenCollectionsWereModified(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	q, ctx, siteID, typ := controlDB.Queries, t.Context(), site.SiteDB.Subdomain, consts.ConnectorTypeNightscout
	jobs := SetupConnectorJobManager(cfg, controlDB)
	enc := func(s string) *string {
		v, err := cfg.Security.EncryptFor(security.PurposeConnector, siteID, s)
		require.NoError(t, err)
		return &v
	}
	all := func(modified int64) map[nsutils.Collection]int64 {
		return map[nsutils.Collection]int64{nsutils.Entries: modified, nsutils.Treatments: modified, nsutils.Devicestatus: modified, nsutils.Profile: modified}
	}
	client := func() *nightscoutClient {
		c, _ := jobs.nightscoutClients.Get(siteID)
		return c
	}
	runSync := func() map[nsutils.Collection]int64 {
		require.NoError(t, jobs.RunConnector(ctx, ConnectorJobParams{SiteID: siteID, Type: typ}))
		return client().lastModified
	}

	// A sync reads entries, treatments, device statuses and profiles and its client remembers when Nightscout says each was last modified
	require.NoError(t, q.CreateConnector(ctx, controldb.CreateConnectorParams{SiteID: siteID, Type: typ, UrlOrUsernameEnc: enc(nightscout_client.TestValidURL), PasswordEnc: enc("token"), Enabled: true}))
	require.Equal(t, all(nightscout_client.TestLastModified), runSync())

	// With them unchanged, the next sync still works and keeps the same times
	require.Equal(t, all(nightscout_client.TestLastModified), runSync())

	// New details may be another Nightscout, so their new client reads everything again
	require.NoError(t, q.UpdateConnector(ctx, controldb.UpdateConnectorParams{SiteID: siteID, Type: typ, PasswordEnc: enc("new-token"), Enabled: true}))
	first := client()
	require.Equal(t, all(nightscout_client.TestLastModified), runSync())
	require.NotSame(t, first, client())
}

func TestNightscoutClientIsKeptBetweenSyncs(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	q, ctx, siteID, typ := controlDB.Queries, t.Context(), site.SiteDB.Subdomain, consts.ConnectorTypeNightscout
	jobs := SetupConnectorJobManager(cfg, controlDB)
	enc := func(s string) *string {
		v, err := cfg.Security.EncryptFor(security.PurposeConnector, siteID, s)
		require.NoError(t, err)
		return &v
	}
	runSync := func() *nightscoutClient {
		require.NoError(t, jobs.RunConnector(ctx, ConnectorJobParams{SiteID: siteID, Type: typ}))
		client, _ := jobs.nightscoutClients.Get(siteID)
		return client
	}

	// The second sync uses the first's client, and so its JWT
	require.NoError(t, q.CreateConnector(ctx, controldb.CreateConnectorParams{SiteID: siteID, Type: typ, UrlOrUsernameEnc: enc(nightscout_client.TestValidURL), PasswordEnc: enc("token"), Enabled: true}))
	first := runSync()
	require.NotNil(t, first)
	require.Same(t, first, runSync())

	// A new token gets a new client, which replaces the old one
	require.NoError(t, q.UpdateConnector(ctx, controldb.UpdateConnectorParams{SiteID: siteID, Type: typ, PasswordEnc: enc("new-token"), Enabled: true}))
	second := runSync()
	require.NotSame(t, first, second)
	require.Equal(t, "new-token", second.token)
	require.Equal(t, 1, jobs.nightscoutClients.Len())
}

func TestNightscoutClientsAreBounded(t *testing.T) {
	cfg, controlDB, _ := testutils.NewControlDBWithSite(t)
	jobs := SetupConnectorJobManager(cfg, controlDB)
	clientFor := func(i int) *nightscoutClient {
		return jobs.nightscoutClientFor(&ConnectorJobInfo{SiteID: fmt.Sprintf("site-%d", i), urlOrUsername: nightscout_client.TestValidURL, password: "token"})
	}

	// Once there are too many, the least recently used site's client is dropped
	first := clientFor(0)
	for i := 1; i < maxNightscoutClients; i++ {
		clientFor(i)
	}
	require.Same(t, first, clientFor(0), "using it makes site-1 the least recently used")
	clientFor(maxNightscoutClients)
	require.Equal(t, maxNightscoutClients, jobs.nightscoutClients.Len())
	require.True(t, jobs.nightscoutClients.Contains("site-0"))
	require.False(t, jobs.nightscoutClients.Contains("site-1"))
}

func TestNightscoutConnectorCopiesEntriesTreatmentsAndDeviceStatuses(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	q, ctx, siteID, typ := controlDB.Queries, t.Context(), site.SiteDB.Subdomain, consts.ConnectorTypeNightscout
	jobs := SetupConnectorJobManager(cfg, controlDB)
	enc := func(s string) *string {
		v, err := cfg.Security.EncryptFor(security.PurposeConnector, siteID, s)
		require.NoError(t, err)
		return &v
	}
	now := float64(time.Now().UnixMilli())
	nightscout_client.TestDocuments = map[string][]any{
		"entries": {map[string]any{"type": "sgv", "sgv": 120, "date": now, "srvModified": now}},
		"treatments": {
			map[string]any{"eventType": "Meal Bolus", "carbs": 40, "insulin": 4, "date": now, "srvCreated": now},
			map[string]any{"eventType": "Something Custom", "date": now},
		},
		"devicestatus": {map[string]any{"device": "openaps://phone", "date": now, "uploaderBattery": 80}},
	}
	t.Cleanup(func() { nightscout_client.TestDocuments = map[string][]any{} })

	// The reading, the meal and the status are copied, and the treatment the site does not know is skipped, not failing the sync
	require.NoError(t, q.CreateConnector(ctx, controldb.CreateConnectorParams{SiteID: siteID, Type: typ, UrlOrUsernameEnc: enc(nightscout_client.TestValidURL), PasswordEnc: enc("token"), Enabled: true}))
	require.NoError(t, jobs.RunConnector(ctx, ConnectorJobParams{SiteID: siteID, Type: typ}))
	readings, err := site.SiteDB.Queries().AllGlucoseReadings(ctx, sitedb.AllGlucoseReadingsParams{Limit: 10})
	require.NoError(t, err)
	require.Len(t, readings, 1)
	require.Equal(t, 120.0, readings[0].Mgdl)
	doses, err := site.SiteDB.Queries().AllInsulinDoses(ctx, sitedb.AllInsulinDosesParams{Limit: 10})
	require.NoError(t, err)
	require.Len(t, doses, 1)
	require.Equal(t, 4.0, doses[0].Dose)
	food, err := site.SiteDB.Queries().AllFoodIntakes(ctx, sitedb.AllFoodIntakesParams{Limit: 10})
	require.NoError(t, err)
	require.Len(t, food, 1)
	reports, err := site.SiteDB.Queries().AllDeviceReports(ctx, sitedb.AllDeviceReportsParams{Limit: 10})
	require.NoError(t, err)
	require.Len(t, reports, 1)
	require.Equal(t, "openaps://phone", *reports[0].CreatedByDeviceName)

	// The skipped treatment is in the site's logs
	logs, err := controlDB.Logs.Queries.SearchLogs(ctx, logsdb.SearchLogsParams{SiteID: &siteID, Limit: 10})
	require.NoError(t, err)
	require.Len(t, logs, 1)
	require.Equal(t, "skipped Nightscout documents the site refused", logs[0].Message)
	require.Contains(t, *logs[0].Attributes, `"collection":"treatments"`)

	// It is an error of the site's connector too, with the document the site refused, to debug it by
	errs, err := controlDB.Logs.Queries.SearchErrors(ctx, logsdb.SearchErrorsParams{SiteID: &siteID, Limit: 10})
	require.NoError(t, err)
	require.Len(t, errs, 1)
	require.Contains(t, errs[0].Message, "the site refused a treatments document")
	require.Contains(t, *errs[0].Attributes, `"kind":"connector"`)
	require.Contains(t, *errs[0].Attributes, `"record":{`)
	require.Contains(t, *errs[0].Attributes, `"eventType":"Something Custom"`)
}

// A refused record is logged and sent to Sentry with its fields' names and types, but not their values, which are
// health data and notes
func TestRefusedRecordIsLoggedWithoutItsValues(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	q, ctx, siteID, typ := controlDB.Queries, t.Context(), site.SiteDB.Subdomain, consts.ConnectorTypeNightscout
	var logs bytes.Buffer
	testutils.UseLogHandler(t, slog.NewTextHandler(&logs, nil))
	enc := func(s string) *string {
		v, err := cfg.Security.EncryptFor(security.PurposeConnector, siteID, s)
		require.NoError(t, err)
		return &v
	}
	nightscout_client.TestDocuments = map[string][]any{
		"treatments": {map[string]any{"eventType": "Something Custom", "notes": "a private note", "carbs": 87.6543, "date": float64(time.Now().UnixMilli())}},
	}
	t.Cleanup(func() { nightscout_client.TestDocuments = map[string][]any{} })

	require.NoError(t, q.CreateConnector(ctx, controldb.CreateConnectorParams{SiteID: siteID, Type: typ, UrlOrUsernameEnc: enc(nightscout_client.TestValidURL), PasswordEnc: enc("token"), Enabled: true}))
	require.NoError(t, SetupConnectorJobManager(cfg, controlDB).RunConnector(ctx, ConnectorJobParams{SiteID: siteID, Type: typ}))
	require.Contains(t, logs.String(), `msg="A connector's record was refused"`)
	require.Contains(t, logs.String(), `record_fields="map[carbs:float64 date:float64 eventType:string notes:string]"`)
	require.NotContains(t, logs.String(), "a private note")
	require.NotContains(t, logs.String(), "87.6543")
}

// A profile store is used long after it starts, so the newest is copied whenever the profiles change, however old, as
// Nightscout's profile editor saves it through v1, without a date. An edit is copied though it was saved by another
// subject on that Nightscout than the sync that made the site's copy.
func TestNightscoutConnectorCopiesTheCurrentProfile(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	q, ctx, siteID, typ := controlDB.Queries, t.Context(), site.SiteDB.Subdomain, consts.ConnectorTypeNightscout
	jobs := SetupConnectorJobManager(cfg, controlDB)
	enc := func(s string) *string {
		v, err := cfg.Security.EncryptFor(security.PurposeConnector, siteID, s)
		require.NoError(t, err)
		return &v
	}
	startDate := time.Now().Add(-30 * 24 * time.Hour).UTC().Format(time.RFC3339)
	nightscout_client.TestDocuments = map[string][]any{"profile": {map[string]any{
		// AAPS uploads it with a v3 identifier of its own besides its _id
		"_id": "6553f1b2c4a1e2d3f4a5b6c7", "identifier": "67af5982-d970-53c2-ab2e-6fa9a85c2f1c", "defaultProfile": "Default", "startDate": startDate, "created_at": startDate,
		"mills": float64(time.Now().Add(-30 * 24 * time.Hour).UnixMilli()), "units": "mg/dl", "srvModified": float64(time.Now().UnixMilli()),
		// Who saved it on that Nightscout, which the site's copy does not keep, as the sync made it
		"subject": "admin",
		"store": map[string]any{"Default": map[string]any{
			"dia": 5, "units": "mg/dl", "timezone": "Pacific/Auckland",
			"basal":       []any{map[string]any{"time": "00:00", "value": 0.8, "timeAsSeconds": 0}},
			"carbratio":   []any{map[string]any{"time": "00:00", "value": 10, "timeAsSeconds": 0}},
			"sens":        []any{map[string]any{"time": "00:00", "value": 50, "timeAsSeconds": 0}},
			"target_low":  []any{map[string]any{"time": "00:00", "value": 90, "timeAsSeconds": 0}},
			"target_high": []any{map[string]any{"time": "00:00", "value": 120, "timeAsSeconds": 0}},
		}},
	}}}
	t.Cleanup(func() { nightscout_client.TestDocuments = map[string][]any{} })
	profileStores := func() []*sitedb.ProfilePreset {
		stores, err := site.SiteDB.Queries().GetMostRecentProfileStore(ctx)
		require.NoError(t, err)
		return stores
	}

	require.NoError(t, q.CreateConnector(ctx, controldb.CreateConnectorParams{SiteID: siteID, Type: typ, UrlOrUsernameEnc: enc(nightscout_client.TestValidURL), PasswordEnc: enc("token"), Enabled: true}))
	require.NoError(t, jobs.RunConnector(ctx, ConnectorJobParams{SiteID: siteID, Type: typ}))
	stores := profileStores()
	require.Len(t, stores, 1)
	require.Equal(t, "Default", stores[0].Name)
	require.True(t, stores[0].IsDefault)

	// Read again, as when the Nightscout's lastModified moves for another profile change, it is not copied twice
	c, _ := jobs.nightscoutClients.Get(siteID)
	c.lastModified = map[nsutils.Collection]int64{}
	require.NoError(t, jobs.RunConnector(ctx, ConnectorJobParams{SiteID: siteID, Type: typ}))
	require.Len(t, profileStores(), 1)
	require.Equal(t, stores[0].ProfileStoreID, profileStores()[0].ProfileStoreID)

	// Nightscout's profile editor saves an edit to the same document, which replaces the copy of it
	doc := nightscout_client.TestDocuments["profile"][0].(map[string]any)
	doc["store"].(map[string]any)["Default"].(map[string]any)["basal"] = []any{map[string]any{"time": "00:00", "value": 0.9, "timeAsSeconds": 0}}
	c.lastModified = map[nsutils.Collection]int64{}
	require.NoError(t, jobs.RunConnector(ctx, ConnectorJobParams{SiteID: siteID, Type: typ}))
	edited := profileStores()
	require.Len(t, edited, 1)
	require.Equal(t, stores[0].ProfileStoreID, edited[0].ProfileStoreID)
	require.JSONEq(t, `[{"time":"00:00","timeAsSeconds":0,"value":0.9}]`, *edited[0].BasalRatesJson)

	// No sync was refused
	errs, err := controlDB.Logs.Queries.SearchErrors(ctx, logsdb.SearchErrorsParams{SiteID: &siteID, Limit: 10})
	require.NoError(t, err)
	require.Empty(t, errs)
}

// When a household moves from a Nightscout to the site, its AAPS keeps the identifier that Nightscout gave each record
// it uploaded there, and updates or deletes the record by it after its URL is the site's. The copy the connector made
// has that identifier, so the update finds it: a temp basal that was running at the move ends, and carbs entered by
// mistake before the move are deleted, on the site too.
func TestNightscoutConnectorCopiesAreUpdatedByTheIdentifierAAPSHas(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	q, ctx, siteID, typ := controlDB.Queries, t.Context(), site.SiteDB.Subdomain, consts.ConnectorTypeNightscout
	jobs := SetupConnectorJobManager(cfg, controlDB)
	secret, err := cfg.Security.EncryptFor(security.PurposeConnector, siteID, "token")
	require.NoError(t, err)
	url, err := cfg.Security.EncryptFor(security.PurposeConnector, siteID, nightscout_client.TestValidURL)
	require.NoError(t, err)
	now := float64(time.Now().Add(-5 * time.Minute).UnixMilli())
	const tempBasal, carbs = "0d6dfb30-1ad5-576a-8bc0-a2c1579618ca", "a2c15796-d970-53c2-ab2e-6fa9a85c2f1c"
	nightscout_client.TestDocuments = map[string][]any{"treatments": {
		map[string]any{"_id": "6553f1b2c4a1e2d3f4a5b6c7", "identifier": tempBasal, "app": "AAPS", "eventType": "Temp Basal", "date": now, "utcOffset": 780.0,
			"absolute": 0.2, "rate": 0.2, "duration": 30.0, "durationInMilliseconds": 1800000.0, "type": "NORMAL", "isValid": true, "srvModified": now, "subject": "aaps"},
		map[string]any{"_id": "6553f1b2c4a1e2d3f4a5b6c8", "identifier": carbs, "app": "AAPS", "eventType": "Carb Correction", "date": now + 1000, "utcOffset": 780.0,
			"carbs": 30.0, "isValid": true, "srvModified": now, "subject": "aaps"},
	}}
	t.Cleanup(func() { nightscout_client.TestDocuments = map[string][]any{} })
	require.NoError(t, q.CreateConnector(ctx, controldb.CreateConnectorParams{SiteID: siteID, Type: typ, UrlOrUsernameEnc: &url, PasswordEnc: &secret, Enabled: true}))
	require.NoError(t, jobs.RunConnector(ctx, ConnectorJobParams{SiteID: siteID, Type: typ}))

	treatments, ok := jobs.nightscoutStore.GetStore(nsutils.Treatments)
	require.True(t, ok)
	siteDB, siteModel, err := controlDB.GetSite(ctx, siteID)
	require.NoError(t, err)
	aaps := (&ConnectorSite{SiteModel: siteModel, SiteDB: siteDB, ControlDB: controlDB, Config: cfg}).siteContext("pwd_phone")

	// AAPS ends the temp basal early: PATCH /api/v3/treatments/<identifier>
	patched, herr := treatments.Patch(ctx, aaps, tempBasal, map[string]any{"identifier": tempBasal, "eventType": "Temp Basal", "duration": 2.0, "durationInMilliseconds": 120000.0, "absolute": 0.2, "rate": 0.2, "isValid": true})
	require.Nil(t, herr)
	require.Equal(t, tempBasal, patched.Identifier())
	require.EqualValues(t, 120000, patched.Fields(true)["durationInMilliseconds"])

	// AAPS deletes the carbs: DELETE /api/v3/treatments/<identifier>
	require.Nil(t, treatments.Delete(ctx, aaps, carbs, false))
	food, err := site.SiteDB.Queries().AllFoodIntakes(ctx, sitedb.AllFoodIntakesParams{Limit: 10})
	require.NoError(t, err)
	require.Empty(t, food)

	// The connector reads the same documents again, as a later sync or a backfill does, each not changed on that
	// Nightscout since. The site's copies stay as AAPS left them: the temp basal ended, the carbs deleted.
	for _, doc := range nightscout_client.TestDocuments["treatments"] {
		doc.(map[string]any)["srvModified"] = now
	}
	c, _ := jobs.nightscoutClients.Get(siteID)
	c.lastModified = map[nsutils.Collection]int64{}
	require.NoError(t, jobs.RunConnector(ctx, ConnectorJobParams{SiteID: siteID, Type: typ}))
	basals, err := site.SiteDB.Queries().AllTempBasals(ctx, sitedb.AllTempBasalsParams{Limit: 10})
	require.NoError(t, err)
	require.Len(t, basals, 1)
	ended, herr := treatments.Get(ctx, aaps, tempBasal, nsquery.Query{})
	require.Nil(t, herr)
	require.EqualValues(t, 120000, ended.Fields(true)["durationInMilliseconds"])
	food, err = site.SiteDB.Queries().AllFoodIntakes(ctx, sitedb.AllFoodIntakesParams{Limit: 10})
	require.NoError(t, err)
	require.Empty(t, food)
}

// A document changed on the Nightscout after the site copied it, as a temp basal AAPS ends there, is copied again
func TestNightscoutConnectorCopiesADocumentChangedOnNightscout(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	q, ctx, siteID, typ := controlDB.Queries, t.Context(), site.SiteDB.Subdomain, consts.ConnectorTypeNightscout
	jobs := SetupConnectorJobManager(cfg, controlDB)
	secret, err := cfg.Security.EncryptFor(security.PurposeConnector, siteID, "token")
	require.NoError(t, err)
	url, err := cfg.Security.EncryptFor(security.PurposeConnector, siteID, nightscout_client.TestValidURL)
	require.NoError(t, err)
	at := float64(time.Now().Add(-5 * time.Minute).UnixMilli())
	const tempBasal = "0d6dfb30-1ad5-576a-8bc0-a2c1579618ca"
	doc := map[string]any{"_id": "6553f1b2c4a1e2d3f4a5b6c7", "identifier": tempBasal, "app": "AAPS", "eventType": "Temp Basal", "date": at, "utcOffset": 780.0,
		"absolute": 0.2, "rate": 0.2, "duration": 30.0, "durationInMilliseconds": 1800000.0, "type": "NORMAL", "isValid": true, "srvModified": at}
	nightscout_client.TestDocuments = map[string][]any{"treatments": {doc}}
	t.Cleanup(func() { nightscout_client.TestDocuments = map[string][]any{} })
	require.NoError(t, q.CreateConnector(ctx, controldb.CreateConnectorParams{SiteID: siteID, Type: typ, UrlOrUsernameEnc: &url, PasswordEnc: &secret, Enabled: true}))
	require.NoError(t, jobs.RunConnector(ctx, ConnectorJobParams{SiteID: siteID, Type: typ}))

	doc["duration"], doc["durationInMilliseconds"], doc["srvModified"] = 2.0, 120000.0, float64(time.Now().Add(time.Minute).UnixMilli())
	c, _ := jobs.nightscoutClients.Get(siteID)
	c.lastModified = map[nsutils.Collection]int64{}
	require.NoError(t, jobs.RunConnector(ctx, ConnectorJobParams{SiteID: siteID, Type: typ}))
	basals, err := site.SiteDB.Queries().AllTempBasals(ctx, sitedb.AllTempBasalsParams{Limit: 10})
	require.NoError(t, err)
	require.Len(t, basals, 1)
	require.EqualValues(t, 2, basals[0].DurationMinutes)
}
