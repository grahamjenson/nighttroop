// Package check_alarms checks each identity's alarms when a site's glucose readings change, and periodically for the
// alarms that wait on time, and sends what it finds through the server's events as alarm events
package check_alarms

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"nighttroop.t1d.nz/background/cron"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/events"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/livedb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/aslog"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/settings"
	"nighttroop.t1d.nz/utils/siteseries"
)

// seriesLength is how long before now the series a check asks its rules of is: twice the longest alarm, so an alarm
// that waits its longest is known for as long again after the newest reading
const seriesLength = 2 * settings.MaxAlarmMinutes * time.Minute

type Checker struct {
	controlDB *db.ControlDB
	config    *config.ServerConfig
	events    *events.SiteBus
	now       func() time.Time

	// pending are the sites whose readings or device statuses changed since they were last checked
	pendingLock sync.Mutex
	pending     map[string]bool

	// checkLock lets one check run at a time, as they share the identities' alarms kept in the live DB
	checkLock sync.Mutex
	// swept are the sites whose alarm events left open were closed since the server started (sweep)
	swept map[string]bool

	// pushing are the checks' alarm pushes still being sent, which no check waits for
	pushing sync.WaitGroup
	// pushLocks has a *sync.Mutex for each site that pushed, held while one check's pushes are sent
	pushLocks sync.Map
}

// SetupCron checks the sites whose readings changed every 5 seconds, and every site with alarms every minute
func SetupCron(c cron.CronScheduler, config *config.ServerConfig, controlDB *db.ControlDB) *Checker {
	checker := NewChecker(config, controlDB)
	c.AddFunc("CheckAlarmsOfNewReadings", "@every 5s", func(ctx context.Context) error { return checker.Check(ctx, false) })
	c.AddFunc("CheckAlarms", "@every 60s", func(ctx context.Context) error { return checker.Check(ctx, true) })
	return checker
}

// NewChecker is a checker that notes each site whose glucose readings or device statuses change, to check it next
func NewChecker(config *config.ServerConfig, controlDB *db.ControlDB) *Checker {
	checker := &Checker{
		controlDB: controlDB, config: config, events: config.Events, now: time.Now,
		pending: map[string]bool{}, swept: map[string]bool{},
	}
	// A handler must not block its publisher, so it only notes the site for the next check
	config.Events.SubscribeAll(func(event events.Event) {
		switch event.Model.(type) {
		case *sitedb.GlucoseReading, *sitedb.DeviceReport:
		default:
			return
		}
		checker.pendingLock.Lock()
		defer checker.pendingLock.Unlock()
		checker.pending[event.SiteID] = true
	})
	return checker
}

// Check checks the sites whose readings changed or whose alerting alarms were snoozed and, with all, every site with
// an alarm turned on or still kept
// See docs/alarms.md#check
func (c *Checker) Check(ctx context.Context, all bool) error {
	c.pendingLock.Lock()
	sites := c.pending
	c.pending = map[string]bool{}
	c.pendingLock.Unlock()

	c.checkLock.Lock()
	defer c.checkLock.Unlock()
	live := c.controlDB.Live.Queries
	snoozed, err := live.SnoozedAlertingSiteIDs(ctx, livedb.SnoozedAlertingSiteIDsParams{Now: c.now().UnixMilli()})
	if err != nil {
		return err
	}
	for _, siteID := range snoozed {
		sites[siteID] = true
	}
	if all {
		withAlarms, err := c.controlDB.Queries.GetSiteIDsWithAlarms(ctx)
		if err != nil {
			return err
		}
		for _, siteID := range withAlarms {
			sites[siteID] = true
		}
		// A site whose alarms were all turned off is checked once more, to clear them
		kept, err := live.AlarmSiteIDs(ctx)
		if err != nil {
			return err
		}
		for _, siteID := range kept {
			sites[siteID] = true
		}
	}
	var errs []error
	for siteID := range sites {
		ctx := aslog.WithSite(ctx, siteID)
		err := c.checkSite(ctx, siteID, c.now().UnixMilli())
		// The cleanup reads the site's open alarm events, so it is not run at each check: only at a site's first check
		// since the server started, and at its first after one that failed, as each can leave one open
		if err != nil {
			delete(c.swept, siteID)
		} else if !c.swept[siteID] {
			err = c.sweep(ctx, siteID, c.now().UnixMilli())
			c.swept[siteID] = err == nil
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// checkSite checks each of a site's enabled identities' alarms, forgetting those of any identity gone
func (c *Checker) checkSite(ctx context.Context, siteID string, now int64) error {
	kept, err := c.loadKept(ctx, siteID)
	if err != nil {
		return err
	}
	siteDB, site, err := c.controlDB.GetSite(ctx, siteID)
	if err != nil || site == nil || siteDB == nil {
		return errors.Join(err, c.forget(ctx, nil, kept, nil))
	}
	turnedOn, err := c.alarmsToCheck(ctx, siteID, site, kept)
	if err != nil {
		return err
	}
	if err := c.forget(ctx, siteDB.Queries(), kept, turnedOn); err != nil || len(turnedOn) == 0 {
		return err
	}
	// One series for every identity's alarms, which reads from the database only what their rules ask of
	series := siteseries.Last(ctx, siteDB.Queries(), seriesLength, time.UnixMilli(now), time.UTC)

	var errs []error
	var pushes []alarmPush
	for identityID, on := range turnedOn {
		last := kept[identityID]
		result, err := alarms.Check(on, last.state(), series, now)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		checked := alarms.Checked{IdentityID: identityID, Notifications: result.Notifications, Alerting: types(result.Alerting), WasAlerting: last.alerting()}
		if len(checked.Notifications) > 0 || !slices.Equal(checked.Alerting, checked.WasAlerting) {
			c.events.Publish(siteID, events.Event{Name: events.Alarm, SiteID: siteID, Attributes: checked, StartedAt: time.UnixMilli(now)})
		}
		errs = append(errs, c.keep(ctx, siteDB.Queries(), siteID, on, last, result.State, checked))
		for _, notification := range result.Notifications {
			// An alarm that cleared has when it became active only as it was kept
			since := cmp.Or(result.State[notification.Type].ActiveSince, last.state()[notification.Type].ActiveSince)
			pushes = append(pushes, alarmPush{identityID: identityID, notification: notification, activeSince: since})
		}
	}
	c.push(ctx, siteID, pushes)
	return errors.Join(errs...)
}

// loadKept reads a site's alarms kept in the live DB from its last check, by identity
func (c *Checker) loadKept(ctx context.Context, siteID string) (map[int64]keptAlarms, error) {
	rows, err := c.controlDB.Live.Queries.SiteAlarms(ctx, livedb.SiteAlarmsParams{SiteID: siteID})
	if err != nil {
		return nil, err
	}
	kept := map[int64]keptAlarms{}
	for _, row := range rows {
		if kept[row.IdentityID] == nil {
			kept[row.IdentityID] = keptAlarms{}
		}
		kept[row.IdentityID][row.Type] = row
	}
	return kept, nil
}

// alarmsToCheck are the alarms of each of a site's enabled identities, by identity: those its settings turn on,
// and none for one that turned them all off but still has some kept, so they are cleared
func (c *Checker) alarmsToCheck(ctx context.Context, siteID string, site *controldb.Site, kept map[int64]keptAlarms) (map[int64][]alarms.Alarm, error) {
	identities, err := c.controlDB.Queries.AllSiteIdentities(ctx, controldb.AllSiteIdentitiesParams{SiteID: siteID})
	if err != nil {
		return nil, err
	}
	// The site's settings are read once, and each identity's over them
	turnedOn, ofSite := map[int64][]alarms.Alarm{}, settings.NewContextSettings(site, nil)
	for _, identity := range identities {
		ofIdentity := *ofSite
		ofIdentity.Identity = settings.SettingsFromJSON(identity.SettingsJson)
		on := alarms.FromSettings(ofIdentity.Values())
		if identity.Enabled && (len(on) > 0 || kept[identity.ID] != nil) {
			turnedOn[identity.ID] = on
		}
	}
	return turnedOn, nil
}

// keep saves an identity's checked state in the live DB for its next check, upserting each alarm whose state is not
// the one kept from the last check and deleting those kept from it without one, and publishes and records each
// alarm's change. on are the identity's alarms, of which one that starts is recorded with its rule.
func (c *Checker) keep(ctx context.Context, q *sitedb.Queries, siteID string, on []alarms.Alarm, last keptAlarms, state alarms.State, checked alarms.Checked) error {
	live, identityID, alerting := c.controlDB.Live.Queries, checked.IdentityID, checked.Alerting
	var errs []error
	for _, t := range alarms.Types {
		s, keep := state[t]
		row := &livedb.Alarm{SiteID: siteID, IdentityID: identityID, Type: t, ActiveSince: s.ActiveSince, NotifiedAt: s.NotifiedAt,
			SnoozedUntil: s.SnoozedUntil, Alerting: slices.Contains(alerting, t)}
		// An alarm that stays as it was, as most do at most checks, is not written again
		if keep && (last[t] == nil || *last[t] != *row) {
			errs = append(errs, live.UpsertAlarm(ctx, livedb.UpsertAlarmParams(*row)))
		} else if !keep && last[t] != nil {
			errs = append(errs, live.DeleteAlarm(ctx, livedb.DeleteAlarmParams{SiteID: siteID, IdentityID: identityID, Type: t, SnoozedUntil: last[t].SnoozedUntil}))
		}
		errs = append(errs, c.publishChange(ctx, q, siteID, last[t], row, on))
	}
	return errors.Join(errs...)
}

// keptAlarms are an identity's alarms kept in the live DB from its last check, by type
type keptAlarms map[alarms.Type]*livedb.Alarm

// state is the kept alarms as the state a check is given
func (k keptAlarms) state() alarms.State {
	state := alarms.State{}
	for t, row := range k {
		state[t] = alarms.AlarmState{ActiveSince: row.ActiveSince, NotifiedAt: row.NotifiedAt, SnoozedUntil: row.SnoozedUntil}
	}
	return state
}

// alerting are the kept alarms that were alerting, in the order a check lists them
func (k keptAlarms) alerting() []alarms.Type {
	var alerting []alarms.Type
	for _, t := range alarms.Types {
		if row := k[t]; row != nil && row.Alerting {
			alerting = append(alerting, t)
		}
	}
	return alerting
}

// forget deletes the kept alarms of a site's identities that are not to be checked, and records in the site's DB, q,
// nil for a site that is gone, that each active one cleared
func (c *Checker) forget(ctx context.Context, q *sitedb.Queries, kept map[int64]keptAlarms, checked map[int64][]alarms.Alarm) error {
	var errs []error
	for identityID, rows := range kept {
		if _, ok := checked[identityID]; ok {
			continue
		}
		for _, row := range rows {
			errs = append(errs, c.controlDB.Live.Queries.DeleteAlarm(ctx, livedb.DeleteAlarmParams{SiteID: row.SiteID, IdentityID: identityID, Type: row.Type, SnoozedUntil: row.SnoozedUntil}))
			errs = append(errs, c.publishChange(ctx, q, row.SiteID, row, &livedb.Alarm{}, nil))
		}
	}
	return errors.Join(errs...)
}

// publishChange publishes the change to an alarm as the alarms collection has it, which has only active alarms, and
// records its creating and deleting in the logs DB's events: it is
// created as it becomes active, updated as it starts or stops alerting, and deleted as it stops being active. Its
// time active is also written to the site's alarm events (record, and closed as it stops), which is the error it
// returns.
func (c *Checker) publishChange(ctx context.Context, q *sitedb.Queries, siteID string, last, row *livedb.Alarm, on []alarms.Alarm) error {
	wasActive, active := last != nil && last.ActiveSince != 0, row.ActiveSince != 0
	switch {
	case !wasActive && active:
		c.events.Publish(siteID, events.ModelChange(siteID, events.Created, row))
		c.controlDB.Logs.AlarmCreatedEvent(ctx, siteID, row.IdentityID, string(row.Type))
		return c.record(ctx, q, row, on)
	case wasActive && !active:
		c.events.Publish(siteID, events.ModelChange(siteID, events.Deleted, last))
		c.controlDB.Logs.AlarmDeletedEvent(ctx, siteID, last.IdentityID, string(last.Type))
		return closeAlarmEvents(ctx, q, last.IdentityID, last.Type, &last.ActiveSince, c.now().UnixMilli(), false)
	case active && last.Alerting != row.Alerting:
		c.events.Publish(siteID, events.ModelChange(siteID, events.Updated, row))
	}
	return nil
}

// record writes to the site's alarm events, once, that an identity's alarm is active from when it became so, with no
// duration until it stops, and why: its rule, and its settings as the values of the rule's variables, from the
// identity's alarms, on. An alarm event of its type left open, as by a restart of the server, ended no later than
// this one starts, so the cleanup first closes it then, with no read. A site that is gone has no q to write to.
func (c *Checker) record(ctx context.Context, q *sitedb.Queries, alarm *livedb.Alarm, on []alarms.Alarm) error {
	if q == nil {
		return nil
	}
	var details any
	if i := slices.IndexFunc(on, func(a alarms.Alarm) bool { return a.Type() == alarm.Type }); i >= 0 {
		details = db.AlarmDetails{Rule: on[i].Rule().String(), Vars: on[i].Vars()}
	}
	event := sitedb.CreateAlarmEventParams{IdentityID: alarm.IdentityID, AlarmType: string(alarm.Type), Kind: db.AlarmActive, OccurredAt: alarm.ActiveSince}
	return errors.Join(closeAlarmEvents(ctx, q, alarm.IdentityID, alarm.Type, nil, alarm.ActiveSince, true), db.RecordAlarmEvent(ctx, q, event, details))
}

// closeAlarmEvents closes, at at in ms, an identity's open alarm event of a type that started at since or, with no
// since, each of them, in one update with no read. With cleanup the event says the cleanup closed it.
func closeAlarmEvents(ctx context.Context, q *sitedb.Queries, identityID int64, t alarms.Type, since *int64, at int64, cleanup bool) error {
	if q == nil {
		return nil
	}
	_, err := q.CloseAlarmEvents(ctx, sitedb.CloseAlarmEventsParams{IdentityID: identityID, AlarmType: string(t), OccurredAt: since, EndedAt: at, Cleanup: cleanup})
	return err
}

// sweep is the cleanup of a site's alarm events left open: it closes, at now, each open one that is not an alarm the
// live DB has as active since the event started, and says in it that the cleanup did. An event is left open when the
// server stops while its alarm is active, as the live DB is then emptied, or when closing it failed. When its alarm
// really stopped is not known, so now, when the cleanup found it, is the earliest time the server knows it was over.
// See docs/alarms.md#sweep
func (c *Checker) sweep(ctx context.Context, siteID string, now int64) error {
	siteDB, _, err := c.controlDB.GetSite(ctx, siteID)
	if err != nil {
		return err
	}
	open, err := siteDB.Queries().OpenAlarmEvents(ctx)
	if err != nil || len(open) == 0 {
		return err
	}
	kept, err := c.loadKept(ctx, siteID)
	if err != nil {
		return err
	}
	var errs []error
	for _, event := range open {
		if row := kept[event.IdentityID][alarms.Type(event.AlarmType)]; row == nil || row.ActiveSince != event.OccurredAt {
			errs = append(errs, closeAlarmEvents(ctx, siteDB.Queries(), event.IdentityID, alarms.Type(event.AlarmType), &event.OccurredAt, now, true))
		}
	}
	return errors.Join(errs...)
}

func types(of []alarms.Alarm) []alarms.Type {
	var types []alarms.Type
	for _, alarm := range of {
		types = append(types, alarm.Type())
	}
	return types
}
