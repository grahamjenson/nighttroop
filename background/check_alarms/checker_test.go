package check_alarms

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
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
	alarms  *alarmsdb.Queries
	control *controldb.Queries
	now     time.Time
	sent    []alarms.Checked
	cfg     *config.ServerConfig
}

func newRig(t *testing.T) *rig {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	r := &rig{t: t, cfg: cfg, site: site.SiteDB.Subdomain, db: site.SiteDB.Queries(), alarms: controlDB.Alarms.Queries, control: controlDB.Queries, now: time.Date(2026, 10, 28, 0, 0, 0, 0, time.UTC)}
	r.checker = NewChecker(cfg, controlDB)
	r.checker.now = func() time.Time { return r.now }
	// A push that failed is sent again soon, so no test waits the server's seconds
	r.checker.pushWaits = []time.Duration{10 * time.Millisecond, 30 * time.Millisecond}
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

	// Another is turned off while its alarm is active, so its alarm goes to inactive on the periodic check, with no push
	other := r.identities()[1].ID
	require.NoError(t, r.control.UpdateSiteIdentityEnabled(ctx, controldb.UpdateSiteIdentityEnabledParams{SiteID: r.site, ID: other, Enabled: false}))
	r.now = r.now.Add(time.Minute)
	sent = r.check(true)
	require.Equal(t, alarms.Checked{IdentityID: other, WasAlerting: []alarms.Type{alarms.UrgentLow}}, sent[other], "it is not notified")
	require.Equal(t, []string{"urgent_low inactive off at 0 open", "urgent_low alerting rule at -1 lasted 1"}, r.transitions(other))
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
	require.Equal(t, []string{"urgent_low awake expired at 0 open", "urgent_low snoozed site at -30 lasted 30"}, r.snoozes(snoozer))
}

func TestAChangeIsCheckedAtOnce(t *testing.T) {
	r := newRig(t)
	require.NoError(t, r.control.UpdateSiteSettings(t.Context(), controldb.UpdateSiteSettingsParams{ID: r.site, SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}}})}))
	identities := r.identities()
	snoozer := identities[0].ID
	checked := make(chan alarms.Checked, 10)
	r.cfg.Events.Subscribe(r.site, func(event events.Event) {
		if event.Name == events.Alarm {
			checked <- event.Attributes.(alarms.Checked)
		}
	})
	next := func(what string) alarms.Checked {
		select {
		case got := <-checked:
			return got
		case <-time.After(10 * time.Second):
			t.Fatal(what, " was not checked")
			return alarms.Checked{}
		}
	}
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.checker.CheckChanges(ctx)
	}()

	// The reading starts each identity's urgent low with no check of the cron
	r.reading(50)
	started := map[int64]alarms.Checked{}
	for range identities {
		got := next("the reading")
		started[got.IdentityID] = got
	}
	require.Equal(t, notified(alarms.Started, alarms.UrgentLow, r.now), started[snoozer].Notifications)
	require.Len(t, started, len(identities))

	// The snooze stops the alarm alerting with no check of the cron
	r.now = r.now.Add(time.Minute)
	r.snooze(snoozer, alarms.UrgentLow, r.now.Add(30*time.Minute))
	require.Equal(t, alarms.Checked{IdentityID: snoozer, WasAlerting: []alarms.Type{alarms.UrgentLow}}, next("the snooze"))
	stop()
	<-done
	require.Contains(t, r.machines(), fmt.Sprint(snoozer, " urgent_low snoozed"))
}

// snooze snoozes an identity's alarm until a time, and publishes it, as the site and a socket's ack do
func (r *rig) snooze(identityID int64, alarm alarms.Type, until time.Time) {
	var rows []*alarmsdb.Snooze
	require.NoError(r.t, r.checker.controlDB.WriteAlarms(r.t.Context(), func(q *alarmsdb.Queries) (err error) {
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
	require.NoError(t, r.control.UpdateSiteIdentitySettings(t.Context(), controldb.UpdateSiteIdentitySettingsParams{ID: identity.ID, SiteID: r.site, SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}}})}))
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

// A check that finds an alarm as the last check left it writes nothing: an alarm that stays active between its
// repeats is checked at each reading, and at most of them nothing of it changes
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
	// With no app to send to, it is not sent, and says why it reached no phone, with the reading it would say
	require.Equal(t, db.PushNotification{Notification: "started", CollapseID: db.CollapseID(r.site, identity, alarms.UrgentLow, r.now.UnixMilli()),
		NoPhone: "no_device", ReadingMgdl: new(60.0)}, pushed)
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

// The machines are in the alarms DB, so a new checker, as after a restart, carries on from them: it does not start an
// alarm again, and repeats it when its repeat is due
func TestANewCheckerCarriesOnFromTheMachines(t *testing.T) {
	r := newRig(t)
	identity := r.identities()[0].ID
	require.NoError(t, r.control.UpdateSiteIdentitySettings(t.Context(), controldb.UpdateSiteIdentitySettingsParams{ID: identity, SiteID: r.site, SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}}})}))
	r.reading(50)
	require.Len(t, r.check(false), 1)

	controlDB := r.checker.controlDB
	r.checker = NewChecker(r.cfg, controlDB)
	r.checker.now = func() time.Time { return r.now }
	r.now = r.now.Add(2 * time.Minute)
	require.Empty(t, r.check(true))
	r.now = r.now.Add(3 * time.Minute)
	require.Equal(t, notified(alarms.Repeated, alarms.UrgentLow, r.now), r.check(true)[identity].Notifications)
}

// A site that is no longer live has its alarms moved to inactive by the periodic check, with no push, as the alarms DB
// still has its machines though its site DB is not open
func TestASiteNoLongerLiveHasItsAlarmsMovedToInactive(t *testing.T) {
	r := newRig(t)
	identity := r.identities()[0].ID
	require.NoError(t, r.control.UpdateSiteIdentitySettings(t.Context(), controldb.UpdateSiteIdentitySettingsParams{ID: identity, SiteID: r.site, SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}}})}))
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

// sitesWithUrgentLow are sites with the urgent low on, each with readings at 100 mg/dL from now back two hours
func sitesWithUrgentLow(t testing.TB, controlDB *db.ControlDB, count int, now time.Time) []*db.SiteCreateResult {
	var sites []*db.SiteCreateResult
	for i := range count {
		site, err := controlDB.CreateSite(t.Context())
		require.NoError(t, err)
		require.NoError(t, controlDB.Queries.UpdateSiteSettings(t.Context(), controldb.UpdateSiteSettingsParams{ID: site.SiteDB.Subdomain,
			SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}, NoData: settings.TimedAlarm{Enabled: new(true)}}})}))
		for r := range 24 {
			_, err := site.SiteDB.Queries().CreateGlucoseReading(t.Context(), sitedb.CreateGlucoseReadingParams{ID: fmt.Sprint(i, "-", r), Mgdl: 100, ReadingType: "sgv",
				OccurredAt: now.Add(-time.Duration(r*5) * time.Minute).UnixMilli(), CreatedByIdentityName: "test"})
			require.NoError(t, err)
		}
		sites = append(sites, site)
	}
	return sites
}

// Many sites are checked at once, each its own: a low reading of each starts the urgent low of each of its identities
func TestManySitesAreCheckedAtOnce(t *testing.T) {
	cfg, controlDB := testutils.NewControlDB(t)
	now := time.Now()
	sites := sitesWithUrgentLow(t, controlDB, 12, now)
	checker := NewChecker(cfg, controlDB)
	var sentLock sync.Mutex
	sent := map[string]int{}
	for _, site := range sites {
		cfg.Events.Subscribe(site.SiteDB.Subdomain, func(event events.Event) {
			if event.Name == events.Alarm {
				sentLock.Lock()
				defer sentLock.Unlock()
				sent[event.SiteID]++
			}
		})
		row, err := site.SiteDB.Queries().CreateGlucoseReading(t.Context(), sitedb.CreateGlucoseReadingParams{ID: "low", Mgdl: 40, ReadingType: "sgv", OccurredAt: now.UnixMilli(), CreatedByIdentityName: "test"})
		require.NoError(t, err)
		cfg.Events.Publish(site.SiteDB.Subdomain, events.ModelChange(site.SiteDB.Subdomain, events.Created, row))
	}
	require.NoError(t, checker.Check(t.Context(), false))
	checker.pushing.Wait()
	sentLock.Lock()
	defer sentLock.Unlock()
	require.Len(t, sent, len(sites))
	for _, site := range sites {
		require.Equal(t, 3, sent[site.SiteDB.Subdomain], "each of its three identities")
	}
}

// The periodic check of sites whose glucose is in range, so no alarm changes
func BenchmarkCheckAll(b *testing.B) {
	cfg, controlDB := testutils.NewControlDB(b)
	sitesWithUrgentLow(b, controlDB, 50, time.Now())
	checker := NewChecker(cfg, controlDB)
	require.NoError(b, checker.Check(context.Background(), true))
	for b.Loop() {
		require.NoError(b, checker.Check(context.Background(), true))
	}
}

// A stored reading dated well ahead of now, 2 hours or 2 days, is not the site's current reading: a real low starts
// the urgent low at its check, not when the time of that reading comes, and no data is measured from the real readings
func TestAReadingDatedWellAheadHidesNoLowAndNoGap(t *testing.T) {
	for _, ahead := range []time.Duration{2 * time.Hour, 48 * time.Hour} {
		r := newRig(t)
		identity := r.identities()[0]
		require.NoError(t, r.control.UpdateSiteIdentitySettings(t.Context(), controldb.UpdateSiteIdentitySettingsParams{ID: identity.ID, SiteID: r.site, SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{
			UrgentLow: settings.Alarm{Enabled: new(true)}, NoData: settings.TimedAlarm{Enabled: new(true), Minutes: new(int64(20))}}})}))
		r.reading(100)
		_, err := r.db.CreateGlucoseReading(t.Context(), sitedb.CreateGlucoseReadingParams{
			ID: "ahead", Mgdl: 120, ReadingType: "sgv", OccurredAt: r.now.Add(ahead).UnixMilli(), CreatedByIdentityName: "test",
		})
		require.NoError(t, err)
		require.Empty(t, r.check(true), ahead)

		// A low, checked a minute after it
		r.now = r.now.Add(4 * time.Minute)
		r.reading(50)
		r.now = r.now.Add(time.Minute)
		require.Equal(t, notified(alarms.Started, alarms.UrgentLow, r.now), r.check(false)[identity.ID].Notifications, ahead)

		// The CGM stops: no data starts 20 minutes after its last reading
		r.now = r.now.Add(19 * time.Minute)
		require.Contains(t, r.check(true)[identity.ID].Notifications, notified(alarms.Started, alarms.NoData, r.now)[0], ahead)
	}
}
