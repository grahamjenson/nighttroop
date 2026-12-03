package connectors

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/background/liteq"
	"nighttroop.t1d.nz/clients/libre_client"
	"nighttroop.t1d.nz/clients/nightscout_client"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/retention"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/jobsdb"
	"nighttroop.t1d.nz/data/sql/logsdb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/security"
	"nighttroop.t1d.nz/utils/testutils"
)

func TestBackfillStartsOneAtATimeAndRecordsWhatItDid(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	q, ctx, siteID, typ := controlDB.Queries, t.Context(), site.SiteDB.Subdomain, consts.ConnectorTypeVirtual
	jobs := SetupConnectorJobManager(cfg, controlDB)
	source := func() *controldb.SiteConnector {
		s, err := q.GetConnector(ctx, controldb.GetConnectorParams{SiteID: siteID, Type: typ})
		require.NoError(t, err)
		return s
	}
	grabJobs := func() []*jobsdb.Job {
		queued, err := liteq.New(controlDB).GrabJobs(ctx, liteq.GrabJobsParams{Queue: CONNECTOR_JOB, Count: 10})
		require.NoError(t, err)
		return queued
	}
	require.NoError(t, q.CreateConnector(ctx, controldb.CreateConnectorParams{SiteID: siteID, Type: typ, Enabled: true}))

	// With no readings, a one day backfill fetches from the midnight before yesterday's, in the site's location, to now
	day := 24 * time.Hour.Milliseconds()
	midnight := func(at int64) int64 { return time.UnixMilli(at).UTC().Truncate(24 * time.Hour).UnixMilli() }
	backfill, err := BackfillRange(ctx, site.SiteDB, typ, 1, time.UTC)
	require.NoError(t, err)
	require.InDelta(t, time.Now().UnixMilli(), backfill.To, 1000)
	require.Equal(t, midnight(backfill.To)-day, backfill.From)

	// It starts once: asking again while it is queued, as a double click does, starts nothing
	require.NoError(t, QueueBackfill(ctx, controlDB, siteID, typ, backfill))
	require.ErrorIs(t, QueueBackfill(ctx, controlDB, siteID, typ, backfill), ErrBackfillRunning)
	queued := grabJobs()
	require.Len(t, queued, 1)
	require.NotNil(t, source().BackfillStartedAt)
	require.Equal(t, int64(1), source().TotalBackfills)

	// Running it writes the virtual readings from that midnight, a CGM's every 5 minutes and 2 a day from a meter, and
	// records how it went on the source and as an event
	require.NoError(t, jobs.workerFunc()(ctx, queued[0]))
	require.NoError(t, controlDB.Jobs.Queries.CompleteJob(ctx, jobsdb.CompleteJobParams{ID: queued[0].ID}))
	readings, err := site.SiteDB.Queries().AllGlucoseReadings(ctx, sitedb.AllGlucoseReadingsParams{Limit: 1000})
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(readings), 24*12+2)
	require.Equal(t, backfill.From+5*time.Minute.Milliseconds(), readings[len(readings)-1].OccurredAt, "the oldest is in the slot after midnight")
	s := source()
	require.Nil(t, s.BackfillStartedAt)
	require.Nil(t, s.LastBackfillError)
	require.Equal(t, backfill.From, *s.LastBackfillFrom)
	require.Equal(t, backfill.To, *s.LastBackfillTo)
	require.NotNil(t, s.LastBackfillDuration)
	require.Greater(t, *s.LastBackfillRecords, int64(len(readings)), "readings, device statuses and treatments")
	require.Equal(t, *s.LastBackfillRecords, s.TotalRecords, "its records are added to the source's total")
	events, err := controlDB.Logs.Queries.SearchEvents(ctx, logsdb.SearchEventsParams{SiteID: &siteID, Limit: 10})
	require.NoError(t, err)
	require.Equal(t, "connector_backfilled", events[0].Name)
	require.NotNil(t, events[0].FinishedAt)
	require.Contains(t, *events[0].Attributes, `"connector_type":"virtual"`)

	// The next backfill starts again, from the midnight a day before the day of the oldest reading now in the site,
	// which is within the recent days it fetches again, so it fetches up to now in one range
	next, err := BackfillRange(ctx, site.SiteDB, typ, 1, time.UTC)
	require.NoError(t, err)
	require.Equal(t, backfill.From-day, next.From)
	require.InDelta(t, time.Now().UnixMilli(), next.To, 1000)
	require.Zero(t, next.RecentTo)
	require.NoError(t, QueueBackfill(ctx, controlDB, siteID, typ, next))
	require.Len(t, grabJobs(), 1)
	require.Equal(t, int64(2), source().TotalBackfills)
}

// A site down for a while, as for a deploy, misses its connector's records, so a backfill also fetches the recent days
// again, as well as the days before its oldest reading, leaving the days between them as they are
func TestBackfillFillsGapsInTheRecentDays(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	q, ctx, siteID, typ := controlDB.Queries, t.Context(), site.SiteDB.Subdomain, consts.ConnectorTypeVirtual
	require.NoError(t, q.CreateConnector(ctx, controldb.CreateConnectorParams{SiteID: siteID, Type: typ, Enabled: true}))
	day, now := 24*time.Hour.Milliseconds(), time.Now().UnixMilli()
	oldest := now - 5*day
	_, err := site.SiteDB.Queries().CreateGlucoseReading(ctx, sitedb.CreateGlucoseReadingParams{ID: "old", Mgdl: 120, ReadingType: "sgv", OccurredAt: oldest, CreatedByIdentityName: "phone"})
	require.NoError(t, err)

	backfill, err := BackfillRange(ctx, site.SiteDB, typ, 1, time.UTC)
	require.NoError(t, err)
	from := time.UnixMilli(oldest).UTC().Truncate(24*time.Hour).UnixMilli() - day
	require.Equal(t, BackfillParams{From: from, To: oldest, RecentFrom: backfill.RecentTo - recentBackfillDays*day, RecentTo: backfill.RecentTo}, backfill)
	require.InDelta(t, now, backfill.RecentTo, 1000)

	require.NoError(t, QueueBackfill(ctx, controlDB, siteID, typ, backfill))
	require.NoError(t, SetupConnectorJobManager(cfg, controlDB).RunConnector(ctx, ConnectorJobParams{SiteID: siteID, Type: typ, Backfill: &backfill}))
	count := func(from, to int64) int {
		readings, err := site.SiteDB.Queries().SearchGlucoseReadings(ctx, sitedb.SearchGlucoseReadingsParams{DateGTE: &from, DateLT: &to, Limit: 1000})
		require.NoError(t, err)
		return len(readings)
	}
	// A day's virtual readings are a CGM's every 5 minutes and 2 from a meter
	require.Equal(t, 24*12+2, count(oldest-day, oldest), "the day before the oldest reading")
	require.Zero(t, count(oldest+1, backfill.RecentFrom), "the days between are left as they are")
	require.InDelta(t, recentBackfillDays*(24*12+2), count(backfill.RecentFrom, backfill.RecentTo+1), 2, "the recent days")
}

// A backfill starts at midnight in the site's location, the days before the day of its oldest reading, so the site's
// data starts at the start of a day there
func TestBackfillRangeStartsAtTheSitesMidnight(t *testing.T) {
	_, _, site := testutils.NewControlDBWithSite(t)
	auckland, err := time.LoadLocation("Pacific/Auckland")
	require.NoError(t, err)
	// 5am in UTC a week ago, before the recent days a backfill fetches again, which is that evening in Auckland
	oldest := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -7).Add(5 * time.Hour)
	_, err = site.SiteDB.Queries().CreateGlucoseReading(t.Context(), sitedb.CreateGlucoseReadingParams{ID: "old", Mgdl: 120, ReadingType: "sgv", OccurredAt: oldest.UnixMilli(), CreatedByIdentityName: "phone"})
	require.NoError(t, err)
	for _, location := range []*time.Location{auckland, time.UTC} {
		backfill, err := BackfillRange(t.Context(), site.SiteDB, consts.ConnectorTypeNightscout, 3, location)
		require.NoError(t, err)
		from := time.UnixMilli(backfill.From).In(location)
		require.Equal(t, [3]int{0, 0, 0}, [3]int{from.Hour(), from.Minute(), from.Second()}, "%s: it starts at midnight there", location)
		year, month, day := oldest.In(location).Date()
		require.Equal(t, time.Date(year, month, day-3, 0, 0, 0, 0, location).UnixMilli(), backfill.From, "%s: 3 days before the oldest reading's day there", location)
		require.Equal(t, oldest.UnixMilli(), backfill.To)
	}
}

func TestBackfillRangeOfDexcomIsTheLastDay(t *testing.T) {
	_, _, site := testutils.NewControlDBWithSite(t)
	backfill, err := BackfillRange(t.Context(), site.SiteDB, consts.ConnectorTypeDexcom, 7, time.UTC)
	require.NoError(t, err)
	require.InDelta(t, time.Now().UnixMilli(), backfill.To, 1000)
	require.Equal(t, backfill.To-24*time.Hour.Milliseconds(), backfill.From)
}

// LibreLinkUp's graph is the last 12 hours, so a Libre backfill fetches those, and runs as a backfill should
func TestLibreBackfillFetchesTheLastTwelveHours(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	q, ctx, siteID, typ := controlDB.Queries, t.Context(), site.SiteDB.Subdomain, consts.ConnectorTypeLibre
	jobs := SetupConnectorJobManager(cfg, controlDB)
	enc := func(s string) *string {
		v, err := cfg.Security.EncryptFor(security.PurposeConnector, siteID, s)
		require.NoError(t, err)
		return &v
	}
	region := "EU"
	require.NoError(t, q.CreateConnector(ctx, controldb.CreateConnectorParams{SiteID: siteID, Type: typ, UrlOrUsernameEnc: enc(libre_client.TestValidEmail), PasswordEnc: enc("p"), Region: &region, Enabled: true}))

	backfill, err := BackfillRange(ctx, site.SiteDB, typ, 7, time.UTC)
	require.NoError(t, err)
	require.InDelta(t, time.Now().UnixMilli(), backfill.To, 1000)
	require.Equal(t, backfill.To-12*time.Hour.Milliseconds(), backfill.From)

	require.NoError(t, QueueBackfill(ctx, controlDB, siteID, typ, backfill))
	require.NoError(t, jobs.RunConnector(ctx, ConnectorJobParams{SiteID: siteID, Type: typ, Backfill: &backfill}))
	s, err := q.GetConnector(ctx, controldb.GetConnectorParams{SiteID: siteID, Type: typ})
	require.NoError(t, err)
	require.Nil(t, s.LastBackfillError, "a Libre backfill runs rather than saying Libre cannot be backfilled")
	require.Nil(t, s.BackfillStartedAt)
	require.Equal(t, int64(1), s.TotalBackfills)
}

func TestNightscoutBackfillCopiesOlderDocuments(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	q, ctx, siteID, typ := controlDB.Queries, t.Context(), site.SiteDB.Subdomain, consts.ConnectorTypeNightscout
	jobs := SetupConnectorJobManager(cfg, controlDB)
	enc := func(s string) *string {
		v, err := cfg.Security.EncryptFor(security.PurposeConnector, siteID, s)
		require.NoError(t, err)
		return &v
	}
	threeDaysAgo := float64(time.Now().Add(-72 * time.Hour).UnixMilli())
	nightscout_client.TestDocuments = map[string][]any{
		"entries":    {map[string]any{"type": "sgv", "sgv": 140, "date": threeDaysAgo}},
		"treatments": {map[string]any{"eventType": "Correction Bolus", "insulin": 2, "date": threeDaysAgo}},
	}
	t.Cleanup(func() { nightscout_client.TestDocuments = map[string][]any{} })
	require.NoError(t, q.CreateConnector(ctx, controldb.CreateConnectorParams{SiteID: siteID, Type: typ, UrlOrUsernameEnc: enc(nightscout_client.TestValidURL), PasswordEnc: enc("token"), Enabled: true}))

	backfill, err := BackfillRange(ctx, site.SiteDB, typ, 7, time.UTC)
	require.NoError(t, err)
	require.NoError(t, QueueBackfill(ctx, controlDB, siteID, typ, backfill))
	require.NoError(t, jobs.RunConnector(ctx, ConnectorJobParams{SiteID: siteID, Type: typ, Backfill: &backfill}))

	readings, err := site.SiteDB.Queries().AllGlucoseReadings(ctx, sitedb.AllGlucoseReadingsParams{Limit: 10})
	require.NoError(t, err)
	require.Len(t, readings, 1)
	require.Equal(t, int64(threeDaysAgo), readings[0].OccurredAt)
	s, err := q.GetConnector(ctx, controldb.GetConnectorParams{SiteID: siteID, Type: typ})
	require.NoError(t, err)
	require.Equal(t, int64(2), *s.LastBackfillRecords)
}

// A site far over its storage has nothing synced or backfilled into it, as its own writes are refused
func TestNightscoutBackfillSkipsASiteOverItsStorage(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	q, ctx, siteID, typ := controlDB.Queries, t.Context(), site.SiteDB.Subdomain, consts.ConnectorTypeNightscout
	enc := func(s string) *string {
		v, err := cfg.Security.EncryptFor(security.PurposeConnector, siteID, s)
		require.NoError(t, err)
		return &v
	}
	nightscout_client.TestDocuments = map[string][]any{
		"entries": {map[string]any{"type": "sgv", "sgv": 140, "date": float64(time.Now().Add(-72 * time.Hour).UnixMilli())}},
	}
	t.Cleanup(func() { nightscout_client.TestDocuments = map[string][]any{} })
	require.NoError(t, q.CreateConnector(ctx, controldb.CreateConnectorParams{SiteID: siteID, Type: typ, UrlOrUsernameEnc: enc(nightscout_client.TestValidURL), PasswordEnc: enc("token"), Enabled: true}))
	model, err := q.GetSite(ctx, controldb.GetSiteParams{ID: siteID})
	require.NoError(t, err)
	require.NoError(t, q.UpdateSiteDBSize(ctx, controldb.UpdateSiteDBSizeParams{ID: siteID, EstimatedDbSizeKb: new(4**model.MaxDbSizeKbLimit + 1)}))

	backfill, err := BackfillRange(ctx, site.SiteDB, typ, 7, time.UTC)
	require.NoError(t, err)
	require.NoError(t, SetupConnectorJobManager(cfg, controlDB).RunConnector(ctx, ConnectorJobParams{SiteID: siteID, Type: typ, Backfill: &backfill}))
	readings, err := site.SiteDB.Queries().AllGlucoseReadings(ctx, sitedb.AllGlucoseReadingsParams{Limit: 10})
	require.NoError(t, err)
	require.Empty(t, readings)
}

func TestOldestDate(t *testing.T) {
	tests := []struct {
		name   string
		docs   []map[string]any
		oldest int64
	}{
		{"no documents", nil, 1000},
		{"the oldest of them", []map[string]any{{"date": 900.0}, {"date": 700.0}, {"date": 800.0}}, 700},
		{"none older", []map[string]any{{"date": 1000.0}}, 1000},
		{"without a date", []map[string]any{{"sgv": 100}}, 1000},
	}
	for _, test := range tests {
		require.Equal(t, test.oldest, oldestDate(test.docs, 1000), test.name)
	}
}

// A Nightscout server can return a document dated before the backfill's start, e.g. a device status whose date is
// not what it filters on. The backfill stops there, rather than asking for documents dated after its start and
// before that one, which none can be, and which a Nightscout server can search until the backfill times out.
func TestNightscoutBackfillStopsAtAPageOlderThanItsStart(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	q, ctx, siteID, typ := controlDB.Queries, t.Context(), site.SiteDB.Subdomain, consts.ConnectorTypeNightscout
	jobs := SetupConnectorJobManager(cfg, controlDB)
	enc := func(s string) *string {
		v, err := cfg.Security.EncryptFor(security.PurposeConnector, siteID, s)
		require.NoError(t, err)
		return &v
	}
	// A full page of statuses from the last day, and one from a month ago; the fake server returns it for any dates
	statuses := []any{map[string]any{"device": "openaps://phone", "date": float64(time.Now().Add(-30 * 24 * time.Hour).UnixMilli())}}
	for i := 1; i < 50; i++ {
		statuses = append(statuses, map[string]any{"device": "openaps://phone", "date": float64(time.Now().Add(-time.Duration(i) * time.Minute).UnixMilli())})
	}
	nightscout_client.TestDocuments = map[string][]any{"devicestatus": statuses}
	t.Cleanup(func() { nightscout_client.TestDocuments = map[string][]any{} })
	require.NoError(t, q.CreateConnector(ctx, controldb.CreateConnectorParams{SiteID: siteID, Type: typ, UrlOrUsernameEnc: enc(nightscout_client.TestValidURL), PasswordEnc: enc("token"), Enabled: true}))

	backfill, err := BackfillRange(ctx, site.SiteDB, typ, 7, time.UTC)
	require.NoError(t, err)
	require.NoError(t, QueueBackfill(ctx, controlDB, siteID, typ, backfill))
	require.NoError(t, jobs.RunConnector(ctx, ConnectorJobParams{SiteID: siteID, Type: typ, Backfill: &backfill}))

	s, err := q.GetConnector(ctx, controldb.GetConnectorParams{SiteID: siteID, Type: typ})
	require.NoError(t, err)
	require.Nil(t, s.LastBackfillError, "the backfill stops at the page older than its start")
}

// A Nightscout backfill copies old device statuses with their IOB, COB and pump's battery, which summaries show, but
// none of their loop status or pump as sent, which are of no use once old; a status the site already had keeps its own
func TestNightscoutBackfillKeepsNoLoopStatus(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	q, ctx, siteID, typ := controlDB.Queries, t.Context(), site.SiteDB.Subdomain, consts.ConnectorTypeNightscout
	enc := func(s string) *string {
		v, err := cfg.Security.EncryptFor(security.PurposeConnector, siteID, s)
		require.NoError(t, err)
		return &v
	}
	threeDaysAgo, twoDaysAgo := time.Now().Add(-72*time.Hour).UnixMilli(), time.Now().Add(-48*time.Hour).UnixMilli()
	openAPS := map[string]any{"iob": map[string]any{"iob": 1.5, "basaliob": 0.5}, "suggested": map[string]any{"COB": 20, "reason": "COB 20", "predBGs": map[string]any{"IOB": []any{120, 118}}}}
	nightscout_client.TestDocuments = map[string][]any{"devicestatus": {
		map[string]any{"device": "openaps://phone", "date": float64(threeDaysAgo), "openaps": openAPS, "pump": map[string]any{"battery": map[string]any{"percent": 60}}},
		map[string]any{"device": "openaps://phone", "date": float64(twoDaysAgo), "openaps": openAPS},
	}}
	t.Cleanup(func() { nightscout_client.TestDocuments = map[string][]any{} })
	// The site already has the later one, as a sync copied it, with its loop status
	kept := `{"iob":{"iob":1.5}}`
	_, err := site.SiteDB.Queries().CreateDeviceReport(ctx, sitedb.CreateDeviceReportParams{ID: "synced", OccurredAt: twoDaysAgo, CreatedByDeviceName: new("openaps://phone"),
		LoopName: new("openaps"), LoopStatusJson: &kept, CreatedByIdentityName: "phone"})
	require.NoError(t, err)
	require.NoError(t, q.CreateConnector(ctx, controldb.CreateConnectorParams{SiteID: siteID, Type: typ, UrlOrUsernameEnc: enc(nightscout_client.TestValidURL), PasswordEnc: enc("token"), Enabled: true}))

	now := time.Now()
	backfill := BackfillParams{From: now.Add(-7 * 24 * time.Hour).UnixMilli(), To: now.Add(-time.Hour).UnixMilli()}
	require.NoError(t, QueueBackfill(ctx, controlDB, siteID, typ, backfill))
	require.NoError(t, SetupConnectorJobManager(cfg, controlDB).RunConnector(ctx, ConnectorJobParams{SiteID: siteID, Type: typ, Backfill: &backfill}))

	reports, err := site.SiteDB.Queries().AllDeviceReports(ctx, sitedb.AllDeviceReportsParams{Limit: 10})
	require.NoError(t, err)
	require.Len(t, reports, 2)
	byDate := map[int64]*sitedb.DeviceReport{}
	for _, report := range reports {
		byDate[report.OccurredAt] = report
	}
	backfilled := byDate[threeDaysAgo]
	require.Nil(t, backfilled.LoopStatusJson, "a backfilled status keeps no loop status")
	require.Equal(t, 1.5, *backfilled.LoopIob, "its IOB is kept")
	require.Equal(t, 20.0, *backfilled.LoopCob, "and its COB")
	require.Nil(t, backfilled.PumpJson, "it keeps no pump as sent")
	require.Equal(t, 60.0, *backfilled.PumpBatteryPercent, "but keeps its pump's battery")
	require.Equal(t, kept, *byDate[twoDaysAgo].LoopStatusJson, "a status the site had keeps its own")
}

// A backfill copies no device status older than 30 days, from a Nightscout, though its server returns one dated
// before the range, or from the virtual source; it copies a newer one without its loop status or pump as sent
func TestBackfillCopiesNoDeviceStatusOlderThan30Days(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	q, ctx, siteID, typ := controlDB.Queries, t.Context(), site.SiteDB.Subdomain, consts.ConnectorTypeNightscout
	enc := func(s string) *string {
		v, err := cfg.Security.EncryptFor(security.PurposeConnector, siteID, s)
		require.NoError(t, err)
		return &v
	}
	daysAgo := func(days int) int64 { return time.Now().Add(-time.Duration(days) * 24 * time.Hour).UnixMilli() }
	// recent is taken once, as asking for it again can land in the next second
	recent := daysAgo(3)
	status := func(date int64) map[string]any {
		return map[string]any{"device": "openaps://phone", "date": float64(date), "openaps": map[string]any{"iob": map[string]any{"iob": 1.5}},
			"pump": map[string]any{"battery": map[string]any{"percent": 60}}}
	}
	nightscout_client.TestDocuments = map[string][]any{
		"entries":      {map[string]any{"type": "sgv", "sgv": 140, "date": float64(daysAgo(40))}},
		"devicestatus": {status(recent), status(daysAgo(40))},
	}
	t.Cleanup(func() { nightscout_client.TestDocuments = map[string][]any{} })
	require.NoError(t, q.CreateConnector(ctx, controldb.CreateConnectorParams{SiteID: siteID, Type: typ, UrlOrUsernameEnc: enc(nightscout_client.TestValidURL), PasswordEnc: enc("token"), Enabled: true}))

	backfill := BackfillParams{From: daysAgo(60), To: daysAgo(1)}
	require.NoError(t, QueueBackfill(ctx, controlDB, siteID, typ, backfill))
	jobs := SetupConnectorJobManager(cfg, controlDB)
	require.NoError(t, jobs.RunConnector(ctx, ConnectorJobParams{SiteID: siteID, Type: typ, Backfill: &backfill}))
	reports, err := site.SiteDB.Queries().AllDeviceReports(ctx, sitedb.AllDeviceReportsParams{Limit: 10})
	require.NoError(t, err)
	require.Len(t, reports, 1, "only the device status from the last 30 days is copied")
	require.Equal(t, recent/1000, reports[0].OccurredAt/1000)
	require.Nil(t, reports[0].LoopStatusJson, "without its loop status")
	require.Nil(t, reports[0].PumpJson, "or its pump as sent")
	require.Equal(t, 1.5, *reports[0].LoopIob, "but with its IOB")
	readings, err := site.SiteDB.Queries().AllGlucoseReadings(ctx, sitedb.AllGlucoseReadingsParams{Limit: 10})
	require.NoError(t, err)
	require.Len(t, readings, 1, "an older reading is still copied")

	// The virtual source's 10 minutes 31 days ago are its readings, without its device statuses
	connectorSite, err := jobs.connectorSite(ctx, siteID)
	require.NoError(t, err)
	end := time.UnixMilli(daysAgo(31))
	_, err = writeVirtualDocuments(ctx, jobs.nightscoutStore, connectorSite.siteContext(virtualIdentity), virtualBackfillDocuments(end.Add(-10*time.Minute), end))
	require.NoError(t, err)
	reports, err = site.SiteDB.Queries().AllDeviceReports(ctx, sitedb.AllDeviceReportsParams{Limit: 10})
	require.NoError(t, err)
	require.Len(t, reports, 1)
	readings, err = site.SiteDB.Queries().AllGlucoseReadings(ctx, sitedb.AllGlucoseReadingsParams{Limit: 10})
	require.NoError(t, err)
	require.Greater(t, len(readings), 1)
}

// A backfill copies every device status, not only those the site job's thinning keeps, so that the site job packages
// their IOB of each 5 minutes before it thins them: to none from 10 days ago, each device's newest in every 5 minutes
// 3 days ago, and every one from the last hour
func TestNightscoutBackfillCopiesEveryDeviceStatusForItsNumbersToBePackaged(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	q, ctx, siteID, typ := controlDB.Queries, t.Context(), site.SiteDB.Subdomain, consts.ConnectorTypeNightscout
	enc := func(s string) *string {
		v, err := cfg.Security.EncryptFor(security.PurposeConnector, siteID, s)
		require.NoError(t, err)
		return &v
	}
	now, minute, hour := time.Now(), time.Minute.Milliseconds(), time.Hour.Milliseconds()
	status := func(device string, date int64) any {
		return map[string]any{"device": device, "date": float64(date), "openaps": map[string]any{"iob": map[string]any{"iob": 1.5}}}
	}
	// Each set starts on the hour, so its buckets are whole: 2 hours every 5 minutes 10 days ago, half an hour every 2½
	// minutes 3 days ago, and 4 statuses in the last 20 minutes, newest first as Nightscout returns them, under one
	// page of 50
	tenDaysAgo, threeDaysAgo := now.Add(-240*time.Hour).UnixMilli()/hour*hour, now.Add(-72*time.Hour).UnixMilli()/hour*hour
	statuses := []any{}
	for i := 1; i <= 4; i++ {
		statuses = append(statuses, status("openaps://phone", now.UnixMilli()-int64(i)*5*minute))
	}
	for i := 11; i >= 0; i-- {
		statuses = append(statuses, status("loop://iPhone", threeDaysAgo+int64(i)*5*minute/2))
	}
	for i := 23; i >= 0; i-- {
		statuses = append(statuses, status("openaps://phone", tenDaysAgo+int64(i)*5*minute))
	}
	nightscout_client.TestDocuments = map[string][]any{"devicestatus": statuses}
	t.Cleanup(func() { nightscout_client.TestDocuments = map[string][]any{} })
	require.NoError(t, q.CreateConnector(ctx, controldb.CreateConnectorParams{SiteID: siteID, Type: typ, UrlOrUsernameEnc: enc(nightscout_client.TestValidURL), PasswordEnc: enc("token"), Enabled: true}))

	backfill := BackfillParams{From: now.Add(-14 * 24 * time.Hour).UnixMilli(), To: now.UnixMilli()}
	require.NoError(t, QueueBackfill(ctx, controlDB, siteID, typ, backfill))
	require.NoError(t, SetupConnectorJobManager(cfg, controlDB).RunConnector(ctx, ConnectorJobParams{SiteID: siteID, Type: typ, Backfill: &backfill}))

	copied := func() []int64 {
		reports, err := site.SiteDB.Queries().AllDeviceReports(ctx, sitedb.AllDeviceReportsParams{Limit: 100})
		require.NoError(t, err)
		dates := []int64{}
		for _, report := range reports {
			dates = append(dates, report.OccurredAt)
		}
		slices.Sort(dates)
		return dates
	}
	want := []int64{}
	// None from 10 days ago is kept as a row: a device status is kept a week
	for i := 0; i < 6; i++ {
		// The newest of each 5 minutes: its second, 2½ minutes in
		want = append(want, threeDaysAgo+int64(i)*5*minute+5*minute/2)
	}
	for i := 4; i >= 1; i-- {
		want = append(want, now.UnixMilli()-int64(i)*5*minute)
	}
	require.Len(t, copied(), 40, "every status is copied")

	// The site job packages their IOB of each 5 minutes, then thins the rows to what it keeps
	_, err := controlDB.PackageSite(ctx, siteID)
	require.NoError(t, err)
	got := copied()
	require.Len(t, got, len(want), "10 of the 40 statuses are kept as rows")
	for i := range want {
		require.Equal(t, want[i]/1000, got[i]/1000, "status %d", i)
	}
	for start, steps := range map[int64]int{tenDaysAgo: 24, threeDaysAgo: 6} {
		values, err := db.ColdSeries(ctx, site.SiteDB.Queries(), retention.IOB, start, start+int64(steps)*5*minute)
		require.NoError(t, err)
		require.Len(t, values, steps)
		for step, value := range values {
			require.Equal(t, 1.5, value, "the IOB of 5 minute step %d is packaged", step)
		}
	}
}

// A backfill that fails part-way loses nothing: the old Nightscout fails on the treatments, and the next backfill
// still fetches every treatment and device status of those days. The old site here answers, as a Nightscout does,
// with only the documents dated in the backfill's ranges.
func TestNightscoutBackfillThatFailsPartWayIsFetchedAgain(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	q, ctx, siteID, typ := controlDB.Queries, t.Context(), site.SiteDB.Subdomain, consts.ConnectorTypeNightscout
	jobs := SetupConnectorJobManager(cfg, controlDB)
	enc := func(s string) *string {
		v, err := cfg.Security.EncryptFor(security.PurposeConnector, siteID, s)
		require.NoError(t, err)
		return &v
	}
	now := time.Now()
	hoursAgo := func(hours int) float64 { return float64(now.Add(-time.Duration(hours) * time.Hour).UnixMilli()) }
	// Readings from 5 days ago to 3, with a bolus and a device status an hour before each. They are made new for each
	// backfill, as copying a document changes it
	const each = 5
	oldSite := func() map[string][]any {
		docs := map[string][]any{}
		for hours := 72; hours < 72+each*12; hours += 12 {
			docs["entries"] = append(docs["entries"], map[string]any{"type": "sgv", "sgv": 140, "date": hoursAgo(hours)})
			docs["treatments"] = append(docs["treatments"], map[string]any{"eventType": "Correction Bolus", "insulin": 2, "date": hoursAgo(hours + 1)})
			docs["devicestatus"] = append(docs["devicestatus"], map[string]any{"device": "openaps://phone", "date": hoursAgo(hours + 1), "openaps": map[string]any{"iob": map[string]any{"iob": 1.5}}})
		}
		return docs
	}
	t.Cleanup(func() { nightscout_client.TestDocuments = map[string][]any{} })
	require.NoError(t, q.CreateConnector(ctx, controldb.CreateConnectorParams{SiteID: siteID, Type: typ, UrlOrUsernameEnc: enc(nightscout_client.TestValidURL), PasswordEnc: enc("token"), Enabled: true}))

	// Queues and runs the backfill the Backfill button would start now
	run := func(treatmentsFail bool) *controldb.SiteConnector {
		backfill, err := BackfillRange(ctx, site.SiteDB, typ, 7, time.UTC)
		require.NoError(t, err)
		nightscout_client.TestDocuments = map[string][]any{}
		for collection, docs := range oldSite() {
			for _, doc := range docs {
				date := time.UnixMilli(int64(doc.(map[string]any)["date"].(float64)))
				if slices.ContainsFunc(backfill.ranges(), func(r [2]time.Time) bool { return !date.Before(r[0]) && !date.After(r[1]) }) {
					nightscout_client.TestDocuments[collection] = append(nightscout_client.TestDocuments[collection], doc)
				}
			}
		}
		if treatmentsFail {
			// More documents than the client reads in one response, so the request for treatments is an error
			nightscout_client.TestDocuments["treatments"] = make([]any, 1001)
		}
		require.NoError(t, QueueBackfill(ctx, controlDB, siteID, typ, backfill))
		require.NoError(t, jobs.RunConnector(ctx, ConnectorJobParams{SiteID: siteID, Type: typ, Backfill: &backfill}))
		s, err := q.GetConnector(ctx, controldb.GetConnectorParams{SiteID: siteID, Type: typ})
		require.NoError(t, err)
		return s
	}

	failed := run(true)
	require.NotNil(t, failed.LastBackfillError, "the Connectors page shows the backfill failed")
	treatments, err := site.SiteDB.Queries().AllInsulinDoses(ctx, sitedb.AllInsulinDosesParams{Limit: 10})
	require.NoError(t, err)
	require.Empty(t, treatments, "the first backfill copied no treatment")

	require.Nil(t, run(false).LastBackfillError)
	treatments, err = site.SiteDB.Queries().AllInsulinDoses(ctx, sitedb.AllInsulinDosesParams{Limit: 10})
	require.NoError(t, err)
	require.Len(t, treatments, each, "the second backfill copied every treatment")
	reports, err := site.SiteDB.Queries().AllDeviceReports(ctx, sitedb.AllDeviceReportsParams{Limit: 10})
	require.NoError(t, err)
	require.Len(t, reports, each, "and every device status")
	readings, err := site.SiteDB.Queries().AllGlucoseReadings(ctx, sitedb.AllGlucoseReadingsParams{Limit: 10})
	require.NoError(t, err)
	require.Len(t, readings, each, "and every reading")
}
