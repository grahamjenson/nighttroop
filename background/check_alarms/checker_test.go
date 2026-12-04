package check_alarms

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/events"
	"nighttroop.t1d.nz/data/sql/alarmsdb"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/logsdb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/data/sql/sqltiming"
	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/settings"
	"nighttroop.t1d.nz/utils/testutils"
)

// rig is a checker of one site, its clock moved by the test, that adds readings as a write through the site would,
// and keeps the alarm events it sends. Its queue sets no timer: a test checks the sites marked, or all with an alarm
// on, as a timer would.
type rig struct {
	t         *testing.T
	checker   *Checker
	site      string
	siteDB    *db.SiteDB
	db        *sitedb.Queries
	alarms    *alarmsdb.Queries
	controlDB *db.ControlDB
	control   *controldb.Queries
	now       time.Time
	sent      []alarms.Checked
	cfg       *config.ServerConfig
}

func newRig(t *testing.T) *rig {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	r := &rig{t: t, cfg: cfg, site: site.SiteDB.Subdomain, siteDB: site.SiteDB, db: site.SiteDB.Queries(), alarms: controlDB.Alarms.Queries, controlDB: controlDB,
		control: controlDB.Queries,
		now:     time.Date(2026, 10, 28, 0, 0, 0, 0, time.UTC)}
	r.checker = r.newChecker()
	cfg.Events.Subscribe(r.site, func(event events.Event) {
		if event.Name == events.Alarm {
			r.sent = append(r.sent, event.Attributes.(alarms.Checked))
		}
	})
	return r
}

// newChecker is a checker on the rig's clock whose queue sets no timer
func (r *rig) newChecker() *Checker {
	checker := NewChecker(r.cfg, r.controlDB)
	checker.now = func() time.Time { return r.now }
	checker.queue.stop()
	return checker
}

// reading adds a reading at the rig's time and publishes it, as the site's writes do
func (r *rig) reading(mgdl float64) {
	row, err := r.db.CreateGlucoseReading(context.Background(), sitedb.CreateGlucoseReadingParams{
		ID: fmt.Sprint(r.now.UnixMilli()), Mgdl: mgdl, ReadingType: "sgv", OccurredAt: r.now.UnixMilli(), CreatedByIdentityName: "test",
	})
	require.NoError(r.t, err)
	r.checker.events.Publish(r.site, events.ModelChange(r.site, events.Created, row))
}

// changed publishes a change of settings, as the site's settings pages do
func (r *rig) changed() {
	r.checker.events.Publish(r.site, events.ModelChange(r.site, events.Updated, &sitemodels.Settings{}))
}

// check checks the sites marked or, with all, every site with an alarm on, as their timers would, waits for their
// pushes, and is what it sent, by identity
func (r *rig) check(all bool) map[int64]alarms.Checked {
	r.sent = nil
	if all {
		require.NoError(r.t, r.checker.CheckAll(context.Background()))
	} else {
		r.drain()
		r.checker.pushing.Wait()
	}
	sent := map[int64]alarms.Checked{}
	for _, checked := range r.sent {
		sent[checked.IdentityID] = checked
	}
	return sent
}

// drain checks each site marked, and does not wait for their pushes
func (r *rig) drain() {
	for {
		siteID, ok := r.checker.queue.next(false)
		if !ok {
			return
		}
		require.NoError(r.t, r.checker.check(context.Background(), siteID))
	}
}

func (r *rig) identities() []*controldb.SiteIdentity {
	identities, err := r.control.AllSiteIdentities(context.Background(), controldb.AllSiteIdentitiesParams{SiteID: r.site})
	require.NoError(r.t, err)
	return identities
}

func notified(kind alarms.Kind, alarm alarms.Type, at time.Time) []alarms.Notification {
	return []alarms.Notification{{Type: alarm, Kind: kind, At: at.UnixMilli()}}
}

// urgentLow are settings with the urgent low on
var urgentLow = settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}}})

func TestEachIdentityIsCheckedOnNewReadingsAndPeriodically(t *testing.T) {
	r := newRig(t)
	ctx := t.Context()
	// The site turns on the urgent low, and one of its identities turns it off for itself
	require.NoError(t, r.control.UpdateSiteSettings(ctx, controldb.UpdateSiteSettingsParams{ID: r.site, SettingsJson: urgentLow}))
	identities := r.identities()
	require.Len(t, identities, 3, "a site starts with three identities")
	off := identities[0]
	require.NoError(t, r.control.UpdateSiteIdentitySettings(ctx, controldb.UpdateSiteIdentitySettingsParams{ID: off.ID, SiteID: r.site, SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(false)}}})}))
	on := []int64{identities[1].ID, identities[2].ID}

	// Nothing is sent before there is a reading under it
	require.Empty(t, r.check(true))
	r.reading(100)
	require.Empty(t, r.check(false))

	// A reading under it starts it for the identities it is on for, as the reading's event marks the site
	r.now = r.now.Add(5 * time.Minute)
	r.reading(50)
	sent := r.check(false)
	require.Len(t, sent, 2)
	for _, id := range on {
		require.Equal(t, alarms.Checked{IdentityID: id, Notifications: notified(alarms.Started, alarms.UrgentLow, r.now),
			Alerting: []alarms.Type{alarms.UrgentLow}}, sent[id])
	}
	require.Empty(t, r.check(false), "a site with no new event is not checked again")

	// Its timer repeats it without a new reading, once its repeat is due
	r.now = r.now.Add(4 * time.Minute)
	require.Empty(t, r.check(true), "nothing changed, so nothing is sent")
	r.now = r.now.Add(time.Minute)
	sent = r.check(true)
	require.Len(t, sent, 2)
	require.Equal(t, notified(alarms.Repeated, alarms.UrgentLow, r.now), sent[on[0]].Notifications)

	// A reading over it clears it, and its machine stays, inactive
	r.now = r.now.Add(time.Minute)
	r.reading(100)
	sent = r.check(false)
	require.Len(t, sent, 2)
	require.Equal(t, alarms.Checked{IdentityID: on[1], Notifications: notified(alarms.Cleared, alarms.UrgentLow, r.now),
		WasAlerting: []alarms.Type{alarms.UrgentLow}}, sent[on[1]])
	require.ElementsMatch(t, []string{fmt.Sprint(on[0], " urgent_low inactive"), fmt.Sprint(on[1], " urgent_low inactive")}, r.machines())
}

func TestNoDataStartsOnThePeriodicCheck(t *testing.T) {
	r := newRig(t)
	identity := r.identities()[0]
	require.NoError(t, r.control.UpdateSiteIdentitySettings(t.Context(), controldb.UpdateSiteIdentitySettingsParams{ID: identity.ID, SiteID: r.site, SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{NoData: settings.TimedAlarm{Enabled: new(true), Minutes: new(int64(20))}}})}))
	r.reading(100)
	require.Empty(t, r.check(false))

	r.now = r.now.Add(20 * time.Minute)
	require.Empty(t, r.check(false), "no event marked the site")
	sent := r.check(true)
	require.Equal(t, map[int64]alarms.Checked{identity.ID: {IdentityID: identity.ID, Notifications: notified(alarms.Started, alarms.NoData, r.now),
		Alerting: []alarms.Type{alarms.NoData}}}, sent)
}

// An alarm turned off while it is active goes to inactive on the check that the change of settings marks, though the
// site no longer has an alarm on
func TestTurningAlarmsOffClearsThem(t *testing.T) {
	r := newRig(t)
	ctx := t.Context()
	identity := r.identities()[0]
	require.NoError(t, r.control.UpdateSiteIdentitySettings(ctx, controldb.UpdateSiteIdentitySettingsParams{ID: identity.ID, SiteID: r.site, SettingsJson: urgentLow}))
	r.reading(50)
	require.Len(t, r.check(false), 1)

	require.NoError(t, r.control.UpdateSiteIdentitySettings(ctx, controldb.UpdateSiteIdentitySettingsParams{ID: identity.ID, SiteID: r.site, SettingsJson: settings.StoredOf(settings.Settings{})}))
	sites, err := r.control.GetSiteIDsWithAlarms(ctx)
	require.NoError(t, err)
	require.NotContains(t, sites, r.site)
	r.now = r.now.Add(time.Minute)
	r.changed()
	require.Equal(t, map[int64]alarms.Checked{identity.ID: {IdentityID: identity.ID, Notifications: notified(alarms.Cleared, alarms.UrgentLow, r.now),
		WasAlerting: []alarms.Type{alarms.UrgentLow}}}, r.check(false))
	require.Equal(t, []string{"urgent_low inactive off at 0 open", "urgent_low alerting rule at -1 lasted 1"}, r.transitions(identity.ID))
}

func TestSitesWithoutAlarmsAreNotChecked(t *testing.T) {
	r := newRig(t)
	sites, err := r.control.GetSiteIDsWithAlarms(t.Context())
	require.NoError(t, err)
	require.NotContains(t, sites, r.site)
	r.reading(40)
	require.Empty(t, r.check(false))
	require.Empty(t, r.check(true))
	require.Empty(t, r.machines())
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

// A disabled identity is not checked, and its active alarms go to inactive, with no push, on the check that turning it
// off marks
func TestDisabledIdentitiesAreNotChecked(t *testing.T) {
	r := newRig(t)
	ctx := t.Context()
	require.NoError(t, r.control.UpdateSiteSettings(ctx, controldb.UpdateSiteSettingsParams{ID: r.site, SettingsJson: urgentLow}))
	disabled := r.identities()[0]
	require.NoError(t, r.control.UpdateSiteIdentityEnabled(ctx, controldb.UpdateSiteIdentityEnabledParams{SiteID: r.site, ID: disabled.ID, Enabled: false}))
	r.reading(50)
	sent := r.check(false)
	require.Len(t, sent, 2)
	require.NotContains(t, sent, disabled.ID)

	// Another is turned off while its alarm is active
	other := r.identities()[1].ID
	require.NoError(t, r.control.UpdateSiteIdentityEnabled(ctx, controldb.UpdateSiteIdentityEnabledParams{SiteID: r.site, ID: other, Enabled: false}))
	r.now = r.now.Add(time.Minute)
	r.checker.events.Publish(r.site, events.ModelChange(r.site, events.Updated, &sitemodels.UserIdentity{}))
	sent = r.check(false)
	require.Equal(t, map[int64]alarms.Checked{other: {IdentityID: other, WasAlerting: []alarms.Type{alarms.UrgentLow}}}, sent, "it is not notified")
	require.Equal(t, []string{"urgent_low inactive off at 0 open", "urgent_low alerting rule at -1 lasted 1"}, r.transitions(other))
}

func TestASnoozeIsTheIdentitysOwn(t *testing.T) {
	r := newRig(t)
	require.NoError(t, r.control.UpdateSiteSettings(t.Context(), controldb.UpdateSiteSettingsParams{ID: r.site, SettingsJson: urgentLow}))
	identities := r.identities()
	snoozer, other := identities[0].ID, identities[1].ID
	r.reading(50)
	require.Len(t, r.check(false), 3)

	// The snooze, written as the site and a socket's ack do, stops it alerting on the check its event marks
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
	require.Equal(t, []string{"urgent_low awake expired at 0 open", "urgent_low snoozed site at -30 lasted 30"}, r.snoozes(snoozer))
}

// snooze snoozes an identity's alarm until a time, and publishes it, as the site and a socket's ack do
func (r *rig) snooze(identityID int64, alarm alarms.Type, until time.Time) {
	var rows []*alarmsdb.Snooze
	require.NoError(r.t, r.controlDB.WriteAlarms(r.t.Context(), func(q *alarmsdb.Queries) (err error) {
		rows, err = db.SnoozeAlarms(r.t.Context(), q, r.site, identityID, []alarms.Type{alarm}, r.now.UnixMilli(), until.UnixMilli(), alarms.BySite)
		return err
	}))
	for _, row := range rows {
		r.checker.events.Publish(r.site, events.ModelChange(r.site, events.Updated, row))
	}
}

// machines are the site's alarm machines, as "identity type state"
func (r *rig) machines() []string {
	rows, err := r.alarms.SiteAlarms(r.t.Context(), alarmsdb.SiteAlarmsParams{SiteID: r.site})
	require.NoError(r.t, err)
	var all []string
	for _, row := range rows {
		all = append(all, fmt.Sprint(row.IdentityID, " ", row.AlarmType, " ", row.State))
	}
	return all
}

// transitions are an identity's alarm transitions, the newest first, as "type state reason at <minutes from the
// rig's time> <lasted minutes, or open>"
func (r *rig) transitions(identity int64) []string {
	rows, err := db.AlarmTransitions(r.t.Context(), r.alarms, r.site, 0, r.now.UnixMilli()+1, &identity, 100)
	require.NoError(r.t, err)
	var all []string
	for _, row := range rows {
		all = append(all, fmt.Sprint(row.AlarmType, " ", row.State, " ", row.Reason, " ", r.lasted(row.OccurredAt, row.EndedAt)))
	}
	return all
}

// snoozes are an identity's snooze transitions, as transitions are its alarm transitions
func (r *rig) snoozes(identity int64) []string {
	rows, err := db.SnoozeTransitions(r.t.Context(), r.alarms, r.site, 0, r.now.UnixMilli()+1, &identity, 100)
	require.NoError(r.t, err)
	var all []string
	for _, row := range rows {
		all = append(all, fmt.Sprint(row.AlarmType, " ", row.State, " ", row.Reason, " ", r.lasted(row.OccurredAt, row.EndedAt)))
	}
	return all
}

func (r *rig) lasted(occurredAt int64, endedAt *int64) string {
	at := fmt.Sprint("at ", (occurredAt-r.now.UnixMilli())/60000)
	if endedAt == nil {
		return at + " open"
	}
	return fmt.Sprint(at, " lasted ", (*endedAt-occurredAt)/60000)
}

func TestEachChangeToAnActiveAlarmIsPublished(t *testing.T) {
	r := newRig(t)
	identity := r.identities()[0]
	require.NoError(t, r.control.UpdateSiteIdentitySettings(t.Context(), controldb.UpdateSiteIdentitySettingsParams{ID: identity.ID, SiteID: r.site, SettingsJson: urgentLow}))
	var changes []string
	r.checker.events.Subscribe(r.site, func(event events.Event) {
		if row, ok := event.Model.(*db.IdentityAlarm); ok {
			changes = append(changes, fmt.Sprintf("%s %s %s snoozed:%v", event.Action, row.Type, row.State, row.SnoozedUntil != nil))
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
	require.Equal(t, []string{"created urgent_low alerting snoozed:false", "updated urgent_low snoozed snoozed:true", "deleted urgent_low inactive snoozed:true"}, changes,
		"it is created as it becomes active, updated as it changes state, and deleted as it becomes inactive")
	require.Equal(t, []string{"urgent_low snoozed site at -1 open"}, r.snoozes(identity.ID), "its snooze stays after it clears")

	// Its creating and deleting are kept in the logs DB's events, newest first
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

// A listed device's status under the battery percent starts the alarm on the check its event marks, its charging
// clears it, and its going quiet for the minutes starts it again on the timer's check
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

// A check that finds an alarm as the last check left it writes nothing: an alarm that stays active between its
// repeats is checked at each reading, and at most of them nothing of it changes
func TestAnAlarmThatStaysAsItWasIsNotWrittenAgain(t *testing.T) {
	r := newRig(t)
	require.NoError(t, r.control.UpdateSiteSettings(t.Context(), controldb.UpdateSiteSettingsParams{ID: r.site, SettingsJson: urgentLow}))
	writes := func() int {
		var logged bytes.Buffer
		testutils.UseLogHandler(t, slog.NewTextHandler(&logged, nil))
		sqltiming.SetSlowThreshold(time.Nanosecond)
		defer sqltiming.SetSlowThreshold(0)
		r.check(false)
		return strings.Count(logged.String(), "query=CreateAlarmTransition ")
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

// Each state an alarm and its snooze go to is one transition, which closes the last: its reason, the rule and
// settings that made the alarm active, and the push it sends
func TestEachTransitionIsRecorded(t *testing.T) {
	r := newRig(t)
	ctx := t.Context()
	identity := r.identities()[0].ID
	require.NoError(t, r.control.UpdateSiteIdentitySettings(ctx, controldb.UpdateSiteIdentitySettingsParams{ID: identity, SiteID: r.site,
		SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}},
			Range: settings.GlucoseRange{UrgentLowMgdl: new(int64(65))}})}))
	r.reading(60)
	r.check(false)
	require.Equal(t, []string{"urgent_low alerting rule at 0 open"}, r.transitions(identity))
	rows, err := db.AlarmTransitions(ctx, r.alarms, r.site, 0, r.now.UnixMilli()+1, &identity, 100)
	require.NoError(t, err)
	var details db.AlarmDetails
	require.NoError(t, json.Unmarshal([]byte(*rows[0].DetailsJson), &details))
	require.Equal(t, db.AlarmDetails{Rule: "last(glucose) < $urgent_low", Vars: map[string]any{"urgent_low": float64(65)}}, details)
	var pushed db.PushNotification
	require.NoError(t, json.Unmarshal([]byte(*rows[0].PushNotificationJson), &pushed))
	require.Equal(t, db.PushNotification{Notification: "started", CollapseID: db.CollapseID(r.site, identity, alarms.UrgentLow, r.now.UnixMilli())}, pushed)
	require.Nil(t, rows[0].PushNotificationAt, "with no app to send to, it is not sent")

	// It repeats, is snoozed and clears: each is a transition, and only the first has details
	r.now = r.now.Add(5 * time.Minute)
	r.check(true)
	r.now = r.now.Add(time.Minute)
	r.snooze(identity, alarms.UrgentLow, r.now.Add(30*time.Minute))
	r.check(false)
	r.now = r.now.Add(time.Minute)
	r.reading(100)
	r.check(false)
	require.Equal(t, []string{"urgent_low inactive rule at 0 open", "urgent_low snoozed snooze at -1 lasted 1",
		"urgent_low alerting repeat at -2 lasted 1", "urgent_low alerting rule at -7 lasted 5"}, r.transitions(identity))
	rows, err = db.AlarmTransitions(ctx, r.alarms, r.site, 0, r.now.UnixMilli()+1, &identity, 100)
	require.NoError(t, err)
	require.Nil(t, rows[0].DetailsJson)
	require.Contains(t, *rows[0].PushNotificationJson, `"notification":"cleared"`, "it notified while active, so it clears")
	require.Equal(t, []string{"urgent_low snoozed site at -1 open"}, r.snoozes(identity))
}

// With wake when urgent on, the urgent low starting ends the snooze of the low, which is then quiet, not snoozed
func TestWakeWhenUrgentEndsASnooze(t *testing.T) {
	r := newRig(t)
	identity := r.identities()[0].ID
	require.NoError(t, r.control.UpdateSiteIdentitySettings(t.Context(), controldb.UpdateSiteIdentitySettingsParams{ID: identity, SiteID: r.site,
		SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)},
			Low: settings.TimedAlarm{Enabled: new(true), Minutes: new(int64(5))}, WakeUrgent: settings.Alarm{Enabled: new(true)}},
			Range: settings.GlucoseRange{LowMgdl: new(int64(72))}})}))
	r.reading(100)
	r.now = r.now.Add(5 * time.Minute)
	r.reading(70)
	require.Equal(t, []alarms.Type{alarms.Low}, r.check(false)[identity].Alerting)
	r.now = r.now.Add(time.Minute)
	r.snooze(identity, alarms.Low, r.now.Add(time.Hour))
	r.check(false)

	r.now = r.now.Add(time.Minute)
	r.reading(50)
	require.Equal(t, []alarms.Type{alarms.UrgentLow}, r.check(false)[identity].Alerting)
	require.Equal(t, []string{"low awake woken at 0 open", "low snoozed site at -1 lasted 1"}, r.snoozes(identity))
	r.now = r.now.Add(time.Minute)
	r.reading(65)
	require.Equal(t, []alarms.Type{alarms.Low}, r.check(false)[identity].Alerting, "its snooze ended, so the low alerts")
}

// A check is due again at the earliest of a repeat, the end of a snooze, and a minute on while an alarm is on, as a rule
// can become true with no new data. A site with no alarm on and no snooze is due no check.
func TestTheNextCheckIsAtTheSitesDeadline(t *testing.T) {
	r := newRig(t)
	ctx := t.Context()
	at := func(d time.Duration) int64 { return r.now.Add(d).UnixMilli() }
	deadline, err := r.checker.CheckSite(ctx, r.site, r.now.UnixMilli())
	require.NoError(t, err)
	require.Zero(t, deadline)

	identity := r.identities()[0].ID
	require.NoError(t, r.control.UpdateSiteIdentitySettings(ctx, controldb.UpdateSiteIdentitySettingsParams{ID: identity, SiteID: r.site, SettingsJson: urgentLow}))
	r.reading(50)
	deadline, err = r.checker.CheckSite(ctx, r.site, r.now.UnixMilli())
	require.NoError(t, err)
	require.Equal(t, at(5*time.Minute), deadline, "its repeat, as the sweep checks it each minute for what has no deadline")
	deadline, err = r.checker.CheckSite(ctx, r.site, at(4*time.Minute+30*time.Second))
	require.NoError(t, err)
	require.Equal(t, at(5*time.Minute), deadline)

	// With the alarm off, its snooze is still due to end
	require.NoError(t, r.control.UpdateSiteIdentitySettings(ctx, controldb.UpdateSiteIdentitySettingsParams{ID: identity, SiteID: r.site, SettingsJson: settings.StoredOf(settings.Settings{})}))
	r.snooze(identity, alarms.UrgentLow, r.now.Add(10*time.Minute))
	deadline, err = r.checker.CheckSite(ctx, r.site, at(5*time.Minute))
	require.NoError(t, err)
	require.Equal(t, at(10*time.Minute), deadline)
}

// The machines are in the alarms DB, so a new checker, as after a restart, carries on from them: it does not start an
// alarm again, and repeats it when its repeat is due
func TestANewCheckerCarriesOnFromTheMachines(t *testing.T) {
	r := newRig(t)
	identity := r.identities()[0].ID
	require.NoError(t, r.control.UpdateSiteIdentitySettings(t.Context(), controldb.UpdateSiteIdentitySettingsParams{ID: identity, SiteID: r.site, SettingsJson: urgentLow}))
	r.reading(50)
	require.Len(t, r.check(false), 1)

	r.checker = r.newChecker()
	r.now = r.now.Add(2 * time.Minute)
	require.Empty(t, r.check(true))
	r.now = r.now.Add(3 * time.Minute)
	require.Equal(t, notified(alarms.Repeated, alarms.UrgentLow, r.now), r.check(true)[identity].Notifications)
}

// With the workers started, a snooze stops its alarm alerting as soon as it is written, with no wait for a timer
func TestASnoozeTakesEffectAtOnce(t *testing.T) {
	r := newRig(t)
	identity := r.identities()[0].ID
	require.NoError(t, r.control.UpdateSiteIdentitySettings(t.Context(), controldb.UpdateSiteIdentitySettingsParams{ID: identity, SiteID: r.site, SettingsJson: urgentLow}))
	r.checker.queue = newQueue()
	r.checker.Start(t.Context())
	t.Cleanup(r.checker.Stop)
	state := func() string { return strings.Join(r.machines(), ",") }

	r.reading(50)
	require.Eventually(t, func() bool { return state() == fmt.Sprint(identity, " urgent_low alerting") }, time.Second, time.Millisecond)
	r.snooze(identity, alarms.UrgentLow, r.now.Add(30*time.Minute))
	require.Eventually(t, func() bool { return state() == fmt.Sprint(identity, " urgent_low snoozed") }, time.Second, time.Millisecond)
}

// A site whose event was lost, as a write that published none, is checked by the next sweep
func TestTheSweepChecksASiteWhoseEventWasLost(t *testing.T) {
	r := newRig(t)
	identity := r.identities()[0].ID
	require.NoError(t, r.control.UpdateSiteIdentitySettings(t.Context(), controldb.UpdateSiteIdentitySettingsParams{ID: identity, SiteID: r.site, SettingsJson: urgentLow}))
	_, err := r.db.CreateGlucoseReading(t.Context(), sitedb.CreateGlucoseReadingParams{
		ID: "lost", Mgdl: 50, ReadingType: "sgv", OccurredAt: r.now.UnixMilli(), CreatedByIdentityName: "test"})
	require.NoError(t, err)
	r.drain()
	require.Empty(t, r.machines(), "no event marked the site")

	require.NoError(t, r.checker.Sweep(t.Context()))
	r.drain()
	require.Equal(t, []string{fmt.Sprint(identity, " urgent_low alerting")}, r.machines())
}

// A site that is no longer live has its alarms moved to inactive by the sweep, with no push, as the alarms DB still has
// its machines though its site DB is not open
func TestASiteNoLongerLiveHasItsAlarmsMovedToInactive(t *testing.T) {
	r := newRig(t)
	identity := r.identities()[0].ID
	require.NoError(t, r.control.UpdateSiteIdentitySettings(t.Context(), controldb.UpdateSiteIdentitySettingsParams{ID: identity, SiteID: r.site, SettingsJson: urgentLow}))
	r.reading(50)
	r.check(false)
	require.Equal(t, []string{fmt.Sprint(identity, " urgent_low alerting")}, r.machines())

	_, err := r.control.DisableSite(t.Context(), controldb.DisableSiteParams{ID: r.site})
	require.NoError(t, err)
	r.now = r.now.Add(time.Minute)
	sent := r.check(true)
	require.Equal(t, []string{fmt.Sprint(identity, " urgent_low inactive")}, r.machines())
	require.Empty(t, sent[identity].Notifications, "a site that is not live pushes nothing")
	require.Empty(t, r.check(true), "and is not checked again, as no machine of it is on")
}

// A check that panics is logged and ends, so its worker goes on to the next site, and the site can be checked again
func TestACheckThatPanicsIsRecovered(t *testing.T) {
	r := newRig(t)
	var logged bytes.Buffer
	testutils.UseLogHandler(t, slog.NewTextHandler(&logged, nil))
	r.checker.now = func() time.Time { panic("broken clock") }
	r.checker.queue.mark(r.site)
	siteID, ok := r.checker.queue.next(false)
	require.True(t, ok)
	require.ErrorContains(t, r.checker.check(t.Context(), siteID), "broken clock")
	require.Contains(t, logged.String(), "A site's alarm check panicked")

	r.checker.queue.mark(r.site)
	_, ok = r.checker.queue.next(false)
	require.True(t, ok, "the site is not left running")
}

// The sweep warns of the sites marked two sweeps ago and not yet checked, as their workers are stuck or too few
func TestTheSweepWarnsOfLateSites(t *testing.T) {
	r := newRig(t)
	var logged bytes.Buffer
	testutils.UseLogHandler(t, slog.NewTextHandler(&logged, nil))
	r.checker.queue.mark(r.site)
	require.NoError(t, r.checker.Sweep(t.Context()))
	require.NotContains(t, logged.String(), "waited too long")

	r.checker.queue.due[r.site] = time.Now().Add(-lateAfter - time.Second)
	require.NoError(t, r.checker.Sweep(t.Context()))
	require.Contains(t, logged.String(), "Sites have waited too long for their alarms to be checked")
	require.Contains(t, logged.String(), "first="+r.site)
}

// The sweep and the trim are cron jobs, so they show in the jobs DB like the others
func TestTheSweepAndTrimAreCronJobs(t *testing.T) {
	r := newRig(t)
	jobs := scheduler{}
	r.checker.SetupCron(jobs)
	require.Contains(t, jobs, "SweepAlarms")
	require.NoError(t, jobs["TrimAlarmTransitions"](t.Context()))
}

// scheduler keeps the jobs added to it, to run them straight away
type scheduler map[string]func(context.Context) error

func (s scheduler) AddFunc(name string, _ string, cmd func(context.Context) error) { s[name] = cmd }
func (s scheduler) AddFuncSoon(name string, _, _ time.Duration, cmd func(context.Context) error) {
	s[name] = cmd
}
