package check_alarms

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/events"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/livedb"
	"nighttroop.t1d.nz/data/sql/logsdb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/data/sql/sqltiming"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/settings"
	"nighttroop.t1d.nz/utils/testutils"
)

// rig is a checker of one site, its clock moved by the test, that adds readings as a write through the site would,
// and keeps the alarm events it sends
type rig struct {
	t       *testing.T
	checker *Checker
	site    string
	db      *sitedb.Queries
	control *controldb.Queries
	now     time.Time
	sent    []alarms.Checked
	cfg     *config.ServerConfig
}

func newRig(t *testing.T) *rig {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	r := &rig{t: t, cfg: cfg, site: site.SiteDB.Subdomain, db: site.SiteDB.Queries(), control: controlDB.Queries, now: time.Date(2026, 10, 28, 0, 0, 0, 0, time.UTC)}
	r.checker = NewChecker(cfg, controlDB)
	r.checker.now = func() time.Time { return r.now }
	cfg.Events.Subscribe(r.site, func(event events.Event) {
		if event.Name == events.Alarm {
			r.sent = append(r.sent, event.Attributes.(alarms.Checked))
		}
	})
	return r
}

// reading adds a reading at the rig's time and publishes it, as the site's writes do
func (r *rig) reading(mgdl float64) {
	row, err := r.db.CreateGlucoseReading(context.Background(), sitedb.CreateGlucoseReadingParams{
		ID: fmt.Sprint(r.now.UnixMilli()), Mgdl: mgdl, ReadingType: "sgv", OccurredAt: r.now.UnixMilli(), CreatedByIdentityName: "test",
	})
	require.NoError(r.t, err)
	r.checker.events.Publish(r.site, events.ModelChange(r.site, events.Created, row))
}

// check runs a check, of the changed sites or all, and is what it sent, by identity
func (r *rig) check(all bool) map[int64]alarms.Checked {
	r.sent = nil
	require.NoError(r.t, r.checker.Check(context.Background(), all))
	r.checker.pushing.Wait()
	sent := map[int64]alarms.Checked{}
	for _, checked := range r.sent {
		sent[checked.IdentityID] = checked
	}
	return sent
}

func (r *rig) identities() []*controldb.SiteIdentity {
	identities, err := r.control.AllSiteIdentities(context.Background(), controldb.AllSiteIdentitiesParams{SiteID: r.site})
	require.NoError(r.t, err)
	return identities
}

func notified(kind alarms.Kind, alarm alarms.Type, at time.Time) []alarms.Notification {
	return []alarms.Notification{{Type: alarm, Kind: kind, At: at.UnixMilli()}}
}

func TestEachIdentityIsCheckedOnNewReadingsAndPeriodically(t *testing.T) {
	r := newRig(t)
	ctx := t.Context()
	// The site turns on the urgent low, and one of its identities turns it off for itself
	require.NoError(t, r.control.UpdateSiteSettings(ctx, controldb.UpdateSiteSettingsParams{ID: r.site, SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}}})}))
	identities := r.identities()
	require.Len(t, identities, 3, "a site starts with three identities")
	off := identities[0]
	require.NoError(t, r.control.UpdateSiteIdentitySettings(ctx, controldb.UpdateSiteIdentitySettingsParams{ID: off.ID, SiteID: r.site, SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(false)}}})}))
	on := []int64{identities[1].ID, identities[2].ID}

	// Nothing is sent before there is a reading under it
	require.Empty(t, r.check(true))
	r.reading(100)
	require.Empty(t, r.check(false))

	// A reading under it starts it for the identities it is on for, on the check of changed sites
	r.now = r.now.Add(5 * time.Minute)
	r.reading(50)
	sent := r.check(false)
	require.Len(t, sent, 2)
	for _, id := range on {
		require.Equal(t, alarms.Checked{IdentityID: id, Notifications: notified(alarms.Started, alarms.UrgentLow, r.now),
			Alerting: []alarms.Type{alarms.UrgentLow}}, sent[id])
	}
	require.Empty(t, r.check(false), "a site whose readings did not change is not checked again")

	// The periodic check repeats it without a new reading, once its repeat is due
	r.now = r.now.Add(4 * time.Minute)
	require.Empty(t, r.check(true), "nothing changed, so nothing is sent")
	r.now = r.now.Add(time.Minute)
	sent = r.check(true)
	require.Len(t, sent, 2)
	require.Equal(t, notified(alarms.Repeated, alarms.UrgentLow, r.now), sent[on[0]].Notifications)

	// A reading over it clears it
	r.now = r.now.Add(time.Minute)
	r.reading(100)
	sent = r.check(false)
	require.Len(t, sent, 2)
	require.Equal(t, alarms.Checked{IdentityID: on[1], Notifications: notified(alarms.Cleared, alarms.UrgentLow, r.now),
		WasAlerting: []alarms.Type{alarms.UrgentLow}}, sent[on[1]])

	// Once its last notification no longer matters, its state is forgotten
	require.NotEmpty(t, r.kept(), "its last notification still matters")
	r.now = r.now.Add(10 * time.Minute)
	require.Empty(t, r.check(true))
	require.Empty(t, r.kept())
}

func TestNoDataStartsOnThePeriodicCheck(t *testing.T) {
	r := newRig(t)
	identity := r.identities()[0]
	require.NoError(t, r.control.UpdateSiteIdentitySettings(t.Context(), controldb.UpdateSiteIdentitySettingsParams{ID: identity.ID, SiteID: r.site, SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{NoData: settings.TimedAlarm{Enabled: new(true), Minutes: new(int64(20))}}})}))
	r.reading(100)
	require.Empty(t, r.check(false))

	r.now = r.now.Add(20 * time.Minute)
	require.Empty(t, r.check(false), "no reading changed")
	sent := r.check(true)
	require.Equal(t, map[int64]alarms.Checked{identity.ID: {IdentityID: identity.ID, Notifications: notified(alarms.Started, alarms.NoData, r.now),
		Alerting: []alarms.Type{alarms.NoData}}}, sent)
}

func TestTurningAlarmsOffClearsThem(t *testing.T) {
	r := newRig(t)
	ctx := t.Context()
	identity := r.identities()[0]
	require.NoError(t, r.control.UpdateSiteIdentitySettings(ctx, controldb.UpdateSiteIdentitySettingsParams{ID: identity.ID, SiteID: r.site, SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}}})}))
	r.reading(50)
	require.Len(t, r.check(false), 1)

	// With every alarm off the site is no longer one with alarms, but its kept state has it checked once more
	require.NoError(t, r.control.UpdateSiteIdentitySettings(ctx, controldb.UpdateSiteIdentitySettingsParams{ID: identity.ID, SiteID: r.site, SettingsJson: settings.StoredOf(settings.Settings{})}))
	sites, err := r.control.GetSiteIDsWithAlarms(ctx)
	require.NoError(t, err)
	require.NotContains(t, sites, r.site)
	r.now = r.now.Add(time.Minute)
	require.Equal(t, map[int64]alarms.Checked{identity.ID: {IdentityID: identity.ID, Notifications: notified(alarms.Cleared, alarms.UrgentLow, r.now),
		WasAlerting: []alarms.Type{alarms.UrgentLow}}}, r.check(true))
}

func TestSitesWithoutAlarmsAreNotChecked(t *testing.T) {
	r := newRig(t)
	sites, err := r.control.GetSiteIDsWithAlarms(t.Context())
	require.NoError(t, err)
	require.NotContains(t, sites, r.site)
	r.reading(40)
	require.Empty(t, r.check(false))
	require.Empty(t, r.check(true))
	require.Empty(t, r.kept())
}

func TestALowWaitsFromTheLastReadingAtOrOverIt(t *testing.T) {
	r := newRig(t)
	ctx := t.Context()
	require.NoError(t, r.control.UpdateSiteSettings(ctx, controldb.UpdateSiteSettingsParams{ID: r.site, SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{Low: settings.TimedAlarm{Enabled: new(true), Minutes: new(int64(5))}}, Range: settings.GlucoseRange{LowMgdl: new(int64(72))}})}))
	r.reading(100)
	r.now = r.now.Add(3 * time.Minute)
	r.reading(70)
	require.Empty(t, r.check(false), "a reading at or over it was 3 minutes ago")
	r.now = r.now.Add(2 * time.Minute)
	r.reading(70)
	sent := r.check(false)
	require.Len(t, sent, 3, "it is 5 minutes since a reading at or over it, for each of the site's identities")
	require.Equal(t, notified(alarms.Started, alarms.Low, r.now), sent[r.identities()[0].ID].Notifications)
}

func TestDisabledIdentitiesAreNotChecked(t *testing.T) {
	r := newRig(t)
	ctx := t.Context()
	require.NoError(t, r.control.UpdateSiteSettings(ctx, controldb.UpdateSiteSettingsParams{ID: r.site, SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}}})}))
	disabled := r.identities()[0]
	require.NoError(t, r.control.UpdateSiteIdentityEnabled(ctx, controldb.UpdateSiteIdentityEnabledParams{SiteID: r.site, ID: disabled.ID, Enabled: false}))
	r.reading(50)
	sent := r.check(false)
	require.Len(t, sent, 2)
	require.NotContains(t, sent, disabled.ID)
}

func TestASnoozeIsTheIdentitysOwn(t *testing.T) {
	r := newRig(t)
	require.NoError(t, r.control.UpdateSiteSettings(t.Context(), controldb.UpdateSiteSettingsParams{ID: r.site, SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}}})}))
	identities := r.identities()
	snoozer, other := identities[0].ID, identities[1].ID
	r.reading(50)
	require.Len(t, r.check(false), 3)

	// The snooze, written as the site and a socket's ack do, stops it alerting on the next check of changed sites
	r.now = r.now.Add(time.Minute)
	r.snooze(snoozer, alarms.UrgentLow, r.now.Add(30*time.Minute))
	sent := r.check(false)
	require.Equal(t, map[int64]alarms.Checked{snoozer: {IdentityID: snoozer, WasAlerting: []alarms.Type{alarms.UrgentLow}}}, sent,
		"only the snoozer's alarm stops alerting")

	// The others still repeat, and the snoozer's does not until its snooze ends
	r.now = r.now.Add(4 * time.Minute)
	sent = r.check(true)
	require.Len(t, sent, 2)
	require.NotContains(t, sent, snoozer)
	require.Equal(t, notified(alarms.Repeated, alarms.UrgentLow, r.now), sent[other].Notifications)
	r.now = r.now.Add(26 * time.Minute)
	require.Equal(t, notified(alarms.Repeated, alarms.UrgentLow, r.now), r.check(true)[snoozer].Notifications)
}

// snooze snoozes an identity's alarm until a time, as the site and a socket's ack do
func (r *rig) snooze(identityID int64, alarm alarms.Type, until time.Time) {
	require.NoError(r.t, r.checker.controlDB.Live.Queries.SnoozeAlarm(context.Background(), livedb.SnoozeAlarmParams{
		SiteID: r.site, IdentityID: identityID, Type: alarm, Until: until.UnixMilli()}))
}

// kept are the site's alarms the checker keeps between checks
func (r *rig) kept() []*livedb.Alarm {
	rows, err := r.checker.controlDB.Live.Queries.SiteAlarms(context.Background(), livedb.SiteAlarmsParams{SiteID: r.site})
	require.NoError(r.t, err)
	return rows
}

func TestEachChangeToAnActiveAlarmIsPublished(t *testing.T) {
	r := newRig(t)
	identity := r.identities()[0]
	require.NoError(t, r.control.UpdateSiteIdentitySettings(t.Context(), controldb.UpdateSiteIdentitySettingsParams{ID: identity.ID, SiteID: r.site, SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}}})}))
	var changes []string
	r.checker.events.Subscribe(r.site, func(event events.Event) {
		if row, ok := event.Model.(*livedb.Alarm); ok {
			changes = append(changes, fmt.Sprintf("%s %s alerting:%v", event.Action, row.Type, row.Alerting))
		}
	})

	r.reading(50)
	r.check(false)
	r.now = r.now.Add(time.Minute)
	r.snooze(identity.ID, alarms.UrgentLow, r.now.Add(30*time.Minute))
	r.check(false)
	r.now = r.now.Add(time.Minute)
	r.reading(100)
	r.check(false)
	require.Equal(t, []string{"created urgent_low alerting:true", "updated urgent_low alerting:false", "deleted urgent_low alerting:false"}, changes,
		"it is created as it becomes active, updated as it stops alerting, and deleted as it stops being active")
	require.NotEmpty(t, r.kept(), "its snooze is kept after it clears")

	// Its creating and deleting are kept in the logs DB's events, newest first, as the live DB's alarms are not
	recorded, err := r.checker.controlDB.Logs.Queries.SearchEvents(t.Context(), logsdb.SearchEventsParams{SiteID: &r.site, Search: new("alarm_"), Limit: 10})
	require.NoError(t, err)
	var names, attributes []string
	for _, event := range recorded {
		names, attributes = append(names, event.Name), append(attributes, *event.Attributes)
	}
	require.Equal(t, []string{"alarm_deleted", "alarm_created"}, names)
	want := fmt.Sprintf(`{"identity_id":%d,"type":"urgent_low"}`, identity.ID)
	require.Equal(t, []string{want, want}, attributes)
}

func TestASnoozeDuringACheckIsKept(t *testing.T) {
	r := newRig(t)
	live := r.checker.controlDB.Live.Queries
	identity := r.identities()[0].ID
	require.NoError(t, r.control.UpdateSiteIdentitySettings(t.Context(), controldb.UpdateSiteIdentitySettingsParams{ID: identity, SiteID: r.site, SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}}})}))
	r.reading(50)
	require.Len(t, r.check(false), 1)
	started := r.kept()[0]

	// A snooze lands after a check read the alarm, before it writes what it found from the alarm unsnoozed: that it
	// still alerts, as it sends
	r.now = r.now.Add(time.Minute)
	until := r.now.Add(30 * time.Minute).UnixMilli()
	r.snooze(identity, alarms.UrgentLow, r.now.Add(30*time.Minute))
	stale := livedb.UpsertAlarmParams(*started)
	require.NoError(t, live.UpsertAlarm(t.Context(), stale))
	require.NoError(t, live.DeleteAlarm(t.Context(), livedb.DeleteAlarmParams{SiteID: r.site, IdentityID: identity, Type: alarms.UrgentLow}))
	kept := *started
	kept.SnoozedUntil = until
	require.Equal(t, []*livedb.Alarm{&kept}, r.kept(), "the snooze is kept, and the alarm is not deleted")

	// The next check of changed sites finds it snoozed while alerting, so stops it alerting for the identity's sockets
	require.Equal(t, map[int64]alarms.Checked{identity: {IdentityID: identity, WasAlerting: []alarms.Type{alarms.UrgentLow}}}, r.check(false))
}

// No data stays on over a gap longer than the longest alarm, as the check reads the newest reading however old it is
func TestNoDataLastsOverALongGap(t *testing.T) {
	r := newRig(t)
	identity := r.identities()[0]
	require.NoError(t, r.control.UpdateSiteIdentitySettings(t.Context(), controldb.UpdateSiteIdentitySettingsParams{ID: identity.ID, SiteID: r.site, SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{NoData: settings.TimedAlarm{Enabled: new(true), Minutes: new(int64(20))}}})}))
	r.reading(100)
	r.check(false)
	r.now = r.now.Add(20 * time.Minute)
	require.Equal(t, notified(alarms.Started, alarms.NoData, r.now), r.check(true)[identity.ID].Notifications)

	r.now = r.now.Add(3 * time.Hour)
	sent := r.check(true)[identity.ID]
	require.Equal(t, notified(alarms.Repeated, alarms.NoData, r.now), sent.Notifications)
	require.Equal(t, []alarms.Type{alarms.NoData}, sent.Alerting)
}

// No data is measured from the newest CGM reading, so a meter reading long after it neither counts as data nor moves
// the readings read back past the CGM's
func TestNoDataIsMeasuredFromTheNewestCGMReading(t *testing.T) {
	r := newRig(t)
	identity := r.identities()[0]
	require.NoError(t, r.control.UpdateSiteIdentitySettings(t.Context(), controldb.UpdateSiteIdentitySettingsParams{ID: identity.ID, SiteID: r.site, SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{NoData: settings.TimedAlarm{Enabled: new(true), Minutes: new(int64(20))}}})}))
	r.reading(100)
	r.now = r.now.Add(3 * time.Hour)
	_, err := r.db.CreateGlucoseReading(t.Context(), sitedb.CreateGlucoseReadingParams{
		ID: "meter", Mgdl: 110, ReadingType: "mbg", OccurredAt: r.now.UnixMilli(), CreatedByIdentityName: "test",
	})
	require.NoError(t, err)
	require.Equal(t, notified(alarms.Started, alarms.NoData, r.now), r.check(true)[identity.ID].Notifications)
}

// A high lasting the longest an alarm can wait starts it, however many readings that is, as from several sources
func TestALongHighAtManyReadingsAMinute(t *testing.T) {
	r := newRig(t)
	identity := r.identities()[0]
	require.NoError(t, r.control.UpdateSiteIdentitySettings(t.Context(), controldb.UpdateSiteIdentitySettingsParams{ID: identity.ID, SiteID: r.site, SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{High: settings.TimedAlarm{Enabled: new(true), Minutes: new(int64(120))}}, Range: settings.GlucoseRange{HighMgdl: new(int64(180))}})}))
	// Ten readings a minute for 120 minutes, each more than 10 mg/dL from the others within a minute, so none is the
	// same glucose as another
	for i := range 120*10 + 1 {
		r.reading(float64(200 + (i%11)*11))
		r.now = r.now.Add(6 * time.Second)
	}
	r.now = r.now.Add(-6 * time.Second)
	require.Equal(t, []alarms.Type{alarms.High}, r.check(false)[identity.ID].Alerting)
}

// status adds a device's status at the rig's time and publishes it, as the site's writes do
func (r *rig) status(device string, battery float64, charging bool) {
	row, err := r.db.CreateDeviceReport(context.Background(), sitedb.CreateDeviceReportParams{
		ID: fmt.Sprint(device, r.now.UnixMilli()), CreatedByDeviceName: &device, DeviceBatteryPercent: &battery, IsDeviceCharging: &charging,
		OccurredAt: r.now.UnixMilli(), CreatedByIdentityName: "test",
	})
	require.NoError(r.t, err)
	r.checker.events.Publish(r.site, events.ModelChange(r.site, events.Created, row))
}

// A listed device's status under the battery percent starts the alarm on the check of changed sites, its charging
// clears it, and its going quiet for the minutes starts it again on the periodic check
func TestDeviceBatteryAlarm(t *testing.T) {
	r := newRig(t)
	identity := r.identities()[0]
	require.NoError(t, r.control.UpdateSiteIdentitySettings(t.Context(), controldb.UpdateSiteIdentitySettingsParams{ID: identity.ID, SiteID: r.site, SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{DeviceBatteryLow: settings.BatteryAlarm{Enabled: new(true), Device: new("phone")}}})}))

	r.status("other", 5, false)
	require.Empty(t, r.check(false), "only the device chosen is checked")
	r.status("phone", 50, false)
	require.Empty(t, r.check(false))

	r.now = r.now.Add(5 * time.Minute)
	r.status("phone", 15, false)
	require.Equal(t, notified(alarms.Started, alarms.DeviceBattery, r.now), r.check(false)[identity.ID].Notifications)

	r.now = r.now.Add(time.Minute)
	r.status("phone", 15, true)
	require.Equal(t, notified(alarms.Cleared, alarms.DeviceBattery, r.now), r.check(false)[identity.ID].Notifications)

	r.now = r.now.Add(30 * time.Minute)
	require.Equal(t, notified(alarms.Started, alarms.DeviceBattery, r.now), r.check(true)[identity.ID].Notifications)
}

// A check that finds an alarm as the last check left it writes nothing to the live DB: an alarm that stays active
// between its repeats is checked at each reading, and at most of them nothing of it changes
func TestAnAlarmThatStaysAsItWasIsNotWrittenAgain(t *testing.T) {
	r := newRig(t)
	require.NoError(t, r.control.UpdateSiteSettings(t.Context(), controldb.UpdateSiteSettingsParams{ID: r.site,
		SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}}})}))
	writes := func() int {
		var logged bytes.Buffer
		testutils.UseLogHandler(t, slog.NewTextHandler(&logged, nil))
		sqltiming.SetSlowThreshold(time.Nanosecond)
		defer sqltiming.SetSlowThreshold(0)
		r.check(false)
		return strings.Count(logged.String(), "query=UpsertAlarm ")
	}
	// The urgent low starts for each identity, and is written
	r.reading(40)
	require.Equal(t, len(r.identities()), writes())
	// A minute after, the next reading finds it as it was: not yet to repeat, so nothing is written
	r.now = r.now.Add(time.Minute)
	r.reading(41)
	require.Zero(t, writes())
	// At its repeat it notifies again, which is written
	r.now = r.now.Add(5 * time.Minute)
	r.reading(42)
	require.Equal(t, len(r.identities()), writes())
}

// recorded are an identity's alarm events that are alarms, the oldest first, each as its type, its details, when it
// started from the rig's time, in minutes, and how many minutes it lasted, or that it is open
func (r *rig) recorded(identity int64) []string {
	events, err := db.AlarmEvents(r.t.Context(), r.db, 0, r.now.UnixMilli()+1, &identity, 100)
	require.NoError(r.t, err)
	var all []string
	for _, event := range slices.Backward(events) {
		if event.Kind != db.AlarmActive {
			continue
		}
		require.Equal(r.t, identity, event.IdentityID)
		var why db.AlarmDetails
		require.NoError(r.t, json.Unmarshal([]byte(*event.DetailsJson), &why))
		lasted := "open"
		if event.DurationMs != nil {
			lasted = fmt.Sprint("lasted ", *event.DurationMs/60000)
		}
		all = append(all, strings.TrimSpace(fmt.Sprint(event.AlarmType, " ", why.Rule, " ", why.Vars, " at ", (event.OccurredAt-r.now.UnixMilli())/60000, " ", lasted, " ", why.Closed)))
	}
	return all
}

// queries are how many times a check ran each of the site DB's alarm event queries: its writes, and the cleanup's read
func (r *rig) queries(all bool) (writes, reads int) {
	var logged bytes.Buffer
	testutils.UseLogHandler(r.t, slog.NewTextHandler(&logged, nil))
	sqltiming.SetSlowThreshold(time.Nanosecond)
	defer sqltiming.SetSlowThreshold(0)
	r.check(all)
	return strings.Count(logged.String(), "query=CreateAlarmEvent ") + strings.Count(logged.String(), "query=CloseAlarmEvents "), strings.Count(logged.String(), "query=OpenAlarmEvents ")
}

// An alarm that starts is written once to the site's alarm events, with its rule and the identity's settings that made
// it true, and no duration. When it clears, that one event is given how long it lasted, in one update. While it stays
// active, and while nothing changes, nothing is written, and the events are not read: only the site's first check
// reads those left open.
func TestAnAlarmIsRecordedOnceFromItsStartForItsDuration(t *testing.T) {
	r := newRig(t)
	ctx := t.Context()
	require.NoError(t, r.control.UpdateSiteSettings(ctx, controldb.UpdateSiteSettingsParams{ID: r.site,
		SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}}})}))
	// One identity has its own urgent low, over the site's
	identities := r.identities()
	own, others := identities[0].ID, []int64{identities[1].ID, identities[2].ID}
	require.NoError(t, r.control.UpdateSiteIdentitySettings(ctx, controldb.UpdateSiteIdentitySettingsParams{ID: own, SiteID: r.site,
		SettingsJson: settings.StoredOf(settings.Settings{Range: settings.GlucoseRange{UrgentLowMgdl: new(int64(65))}})}))
	writes := func() int {
		writes, reads := r.queries(false)
		require.Zero(t, reads, "a check after the site's first reads no alarm event")
		return writes
	}

	// A reading under the identity's own urgent low, and not the site's, starts only its alarm: one event, after one
	// update that closes any left open. It is the site's first check, so the cleanup reads the open events, once.
	r.reading(60)
	started, reads := r.queries(false)
	require.Equal(t, []int{2, 1}, []int{started, reads})
	require.Equal(t, []string{"urgent_low last(glucose) < $urgent_low map[urgent_low:65] at 0 open"}, r.recorded(own))
	require.Empty(t, r.recorded(others[0]))

	// One under the site's starts the others', each with the site's value, and the first stays as it was
	r.now = r.now.Add(5 * time.Minute)
	r.reading(50)
	require.Equal(t, 4, writes())
	for _, other := range others {
		require.Equal(t, []string{"urgent_low last(glucose) < $urgent_low map[urgent_low:56] at 0 open"}, r.recorded(other))
	}
	require.Len(t, r.recorded(own), 1)

	// It stays active over more checks, with new readings, a repeat and no change: nothing is written
	for range 3 {
		r.now = r.now.Add(5 * time.Minute)
		r.reading(51)
		require.Zero(t, writes())
		require.Zero(t, writes())
	}
	require.Len(t, r.recorded(own), 1)

	// A reading over the site's and under the identity's clears the others', and one over both clears the last: each
	// is one update of its event, which then has how long the alarm was active
	r.now = r.now.Add(5 * time.Minute)
	r.reading(60)
	require.Equal(t, 2, writes())
	require.Equal(t, []string{"urgent_low last(glucose) < $urgent_low map[urgent_low:56] at -20 lasted 20"}, r.recorded(others[1]))
	require.Equal(t, []string{"urgent_low last(glucose) < $urgent_low map[urgent_low:65] at -25 open"}, r.recorded(own))
	r.now = r.now.Add(5 * time.Minute)
	r.reading(100)
	require.Equal(t, 1, writes())
	require.Equal(t, []string{"urgent_low last(glucose) < $urgent_low map[urgent_low:65] at -30 lasted 30"}, r.recorded(own))
	require.Zero(t, writes())

	// Its next time active is an event of its own
	r.now = r.now.Add(5 * time.Minute)
	r.reading(60)
	require.Equal(t, 2, writes())
	require.Equal(t, []string{"urgent_low last(glucose) < $urgent_low map[urgent_low:65] at -35 lasted 30", "urgent_low last(glucose) < $urgent_low map[urgent_low:65] at 0 open"}, r.recorded(own))
	for _, other := range others {
		require.Len(t, r.recorded(other), 1)
	}
}

// restart is the server stopping and starting: the live DB, which has the alarms only while the server runs, is
// emptied, and a new checker has swept no site
func (r *rig) restart() {
	live := r.checker.controlDB.Live.Queries
	for _, row := range r.kept() {
		require.NoError(r.t, live.DeleteAlarm(r.t.Context(), livedb.DeleteAlarmParams{SiteID: r.site, IdentityID: row.IdentityID, Type: row.Type, SnoozedUntil: row.SnoozedUntil}))
	}
	r.checker.swept = map[string]bool{}
}

// urgentLowRig is a rig whose first identity alone has the urgent low on, active from a reading at the rig's time
func urgentLowRig(t *testing.T) (*rig, int64) {
	r := newRig(t)
	identity := r.identities()[0].ID
	require.NoError(t, r.control.UpdateSiteIdentitySettings(t.Context(), controldb.UpdateSiteIdentitySettingsParams{ID: identity, SiteID: r.site,
		SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}}})}))
	r.reading(50)
	r.check(false)
	require.Equal(t, []string{open + " at 0 open"}, r.recorded(identity))
	return r, identity
}

const open = "urgent_low last(glucose) < $urgent_low map[urgent_low:56]"

// The server restarts while an alarm is active, and the alarm is still active after: the check finds it as newly
// started, so its event left open is closed by the cleanup when the new one starts, which is the latest it ended
func TestAnAlarmLeftOpenByARestartIsClosedWhenItStartsAgain(t *testing.T) {
	r, identity := urgentLowRig(t)
	r.restart()
	r.now = r.now.Add(10 * time.Minute)
	writes, reads := r.queries(true)
	require.Equal(t, []int{2, 1}, []int{writes, reads}, "the update that closes it, with no read, and the new event: the first check's cleanup then finds nothing to close")
	require.Equal(t, []string{open + " at -10 lasted 10 cleanup", open + " at 0 open"}, r.recorded(identity))

	// The new one clears as any does: its end is exact, so it is not the cleanup's
	r.now = r.now.Add(5 * time.Minute)
	r.reading(100)
	r.check(false)
	require.Equal(t, []string{open + " at -15 lasted 10 cleanup", open + " at -5 lasted 5"}, r.recorded(identity))
}

// The server restarts while an alarm is active, and the alarm is not active after: no check finds it stop, so the
// cleanup of the site's first check closes its event then, the first time the server knows it is over
func TestAnAlarmLeftOpenByARestartIsClosedByTheCleanup(t *testing.T) {
	r, identity := urgentLowRig(t)
	r.now = r.now.Add(3 * time.Minute)
	r.reading(100)
	r.restart()
	r.now = r.now.Add(4 * time.Minute)
	writes, reads := r.queries(true)
	require.Equal(t, []int{1, 1}, []int{writes, reads})
	require.Equal(t, []string{open + " at -7 lasted 7 cleanup"}, r.recorded(identity))
	// The site is swept once: the checks after read no alarm event, and write none
	r.now = r.now.Add(time.Minute)
	r.reading(101)
	writes, reads = r.queries(false)
	require.Equal(t, []int{0, 0}, []int{writes, reads})
	writes, reads = r.queries(true)
	require.Equal(t, []int{0, 0}, []int{writes, reads})
	require.Equal(t, []string{open + " at -8 lasted 7 cleanup"}, r.recorded(identity))
}

// An alarm turned off while it is active, and the alarm of an identity that is disabled, stop then: each event is
// closed by the check that finds it, at that check, as an alarm that clears is
func TestAnAlarmTurnedOffOrOfADisabledIdentityIsClosed(t *testing.T) {
	r, identity := urgentLowRig(t)
	ctx := t.Context()
	r.now = r.now.Add(2 * time.Minute)
	require.NoError(t, r.control.UpdateSiteIdentitySettings(ctx, controldb.UpdateSiteIdentitySettingsParams{ID: identity, SiteID: r.site, SettingsJson: settings.StoredOf(settings.Settings{})}))
	r.check(true)
	require.Equal(t, []string{open + " at -2 lasted 2"}, r.recorded(identity))
	require.Empty(t, r.kept())

	// On again, it starts again, and its identity is then disabled
	require.NoError(t, r.control.UpdateSiteIdentitySettings(ctx, controldb.UpdateSiteIdentitySettingsParams{ID: identity, SiteID: r.site,
		SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}}})}))
	r.now = r.now.Add(time.Minute)
	r.check(true)
	require.Equal(t, []string{open + " at -3 lasted 2", open + " at 0 open"}, r.recorded(identity))
	require.NoError(t, r.control.UpdateSiteIdentityEnabled(ctx, controldb.UpdateSiteIdentityEnabledParams{SiteID: r.site, ID: identity, Enabled: false}))
	r.now = r.now.Add(3 * time.Minute)
	writes, reads := r.queries(true)
	require.Equal(t, []int{1, 0}, []int{writes, reads})
	require.Equal(t, []string{open + " at -6 lasted 2", open + " at -3 lasted 3"}, r.recorded(identity))
	require.Empty(t, r.kept())
}

// An alarm clears and its event cannot be closed: the event stays open, and the check fails. The alarm's next start
// closes it, as the cleanup's, when it starts.
func TestAnAlarmEventThatCouldNotBeClosedIsClosedByTheCleanup(t *testing.T) {
	r, identity := urgentLowRig(t)
	live := r.checker.controlDB.Live.Queries
	// The alarm stops, as a check finds it, but the update of its event fails
	stopped := r.kept()[0]
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	r.now = r.now.Add(2 * time.Minute)
	require.NoError(t, live.DeleteAlarm(t.Context(), livedb.DeleteAlarmParams{SiteID: r.site, IdentityID: identity, Type: alarms.UrgentLow}))
	require.Error(t, r.checker.publishChange(cancelled, r.db, r.site, stopped, &livedb.Alarm{}, nil))
	require.Equal(t, []string{open + " at -2 open"}, r.recorded(identity))

	// Checks with nothing to find leave it: they read no alarm event
	r.reading(100)
	writes, reads := r.queries(false)
	require.Equal(t, []int{0, 0}, []int{writes, reads})
	r.now = r.now.Add(6 * time.Minute)
	r.reading(50)
	r.check(false)
	require.Equal(t, []string{open + " at -8 lasted 8 cleanup", open + " at 0 open"}, r.recorded(identity))

	// A check that fails can leave an event open too, so its site is swept again at its next check that passes. Here
	// the check fails as there is no such site.
	r.checker.swept["gone"], r.checker.pending["gone"] = true, true
	require.ErrorIs(t, r.checker.Check(t.Context(), false), db.ErrSiteNotFound)
	require.Equal(t, map[string]bool{r.site: true}, r.checker.swept)
}
