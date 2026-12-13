// Package check_alarms checks each identity's alarms when a site's glucose readings change or an alarm is snoozed,
// and periodically for the alarms that wait on time, moving each alarm and snooze machine (docs/alarms.md), and sends
// what it finds through the server's events as alarm events
package check_alarms

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"slices"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
	"nighttroop.t1d.nz/background/cron"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/events"
	"nighttroop.t1d.nz/data/sql/alarmsdb"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/aslog"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/settings"
	"nighttroop.t1d.nz/utils/siteseries"
	"nighttroop.t1d.nz/utils/sugarql"
)

// seriesLength is how long before now the series a check asks its rules of is: twice the longest alarm, so an alarm
// that waits its longest is known for as long again after the newest reading
const seriesLength = 2 * settings.MaxAlarmMinutes * time.Minute

const (
	// settle is how long after a site's last new reading its readings are still arriving: an uploader that was
	// offline sends its backlog as many requests, the oldest first, some milliseconds apart
	settle = 30 * time.Second
	// maxHold is the longest a site's alarms are held for from the first reading of those arriving, so readings that
	// never stop arriving old, as from a clock that is behind, are checked as before
	maxHold = 5 * time.Minute
)

// staleAfter is how old the newest reading is when it is no longer glucose now (the hold of SugarQL's glucose): a
// check of readings that are arriving does not start or clear an alarm on one older, as it may be the first of a
// backlog
var staleAfter = sugarql.Catalog[sugarql.Glucose].Hold

type Checker struct {
	controlDB *db.ControlDB
	config    *config.ServerConfig
	events    *events.SiteBus
	now       func() time.Time

	// pending are the sites whose readings or device statuses changed, or whose alarms were snoozed, since they were
	// last checked
	pendingLock sync.Mutex
	pending     map[string]bool
	// arriving is, of each site with a new reading in the last settle, when the first and the last of its readings
	// that arrive less than settle apart were published, in ms (see held)
	arriving map[string][2]int64

	// changed is signalled when a site's readings or device statuses change, or its alarms are snoozed, so
	// CheckChanges checks the site at once
	changed chan struct{}

	// checkLock lets one check run at a time, as they share the machines in the alarms DB
	checkLock sync.Mutex

	// pushing are the checks' alarm pushes still being sent, which no check waits for
	pushing sync.WaitGroup
	// pushTurns has, for each site and each push registration with pushes not all sent, a channel that closes when
	// the last of them queued is done (see turn)
	pushTurnsLock sync.Mutex
	pushTurns     map[any]chan struct{}
	// pushWaits are how long a push that failed, and can pass, waits before it is sent again, and again
	pushWaits []time.Duration
	// stopping closes as the server stops (StopPushRetries): a push that fails after that is not sent again
	stopping        chan struct{}
	StopPushRetries func()
	// stopped is that Stop began, under stopLock: then no check runs and no push starts, as Stop waits for pushing
	stopLock sync.Mutex
	stopped  bool
}

// SetupCron checks the sites whose readings changed or whose alarms were snoozed every 5 seconds, and every site with
// alarms every minute, and deletes the transitions older than db.TransitionDays
func SetupCron(c cron.CronScheduler, config *config.ServerConfig, controlDB *db.ControlDB) *Checker {
	checker := NewChecker(config, controlDB)
	c.AddFunc("CheckAlarmsOfNewReadings", "@every 5s", func(ctx context.Context) error { return checker.Check(ctx, false) })
	c.AddFunc("CheckAlarms", "@every 60s", func(ctx context.Context) error { return checker.Check(ctx, true) })
	c.AddFunc("TrimAlarmTransitions", fmt.Sprintf("@every %ds", config.UpkeepIntervalInSeconds), func(ctx context.Context) error {
		_, err := controlDB.TrimAlarmTransitions(ctx, checker.now())
		return err
	})
	return checker
}

// NewChecker is a checker that notes each site whose glucose readings or device statuses change, or whose alarms are
// snoozed, to check it next
func NewChecker(config *config.ServerConfig, controlDB *db.ControlDB) *Checker {
	checker := &Checker{
		controlDB: controlDB, config: config, events: config.Events, now: time.Now,
		pending: map[string]bool{}, arriving: map[string][2]int64{}, changed: make(chan struct{}, 1),
		pushTurns: map[any]chan struct{}{}, pushWaits: pushWaits, stopping: make(chan struct{}),
	}
	checker.StopPushRetries = sync.OnceFunc(func() { close(checker.stopping) })
	// A handler must not block its publisher, so it only notes the site, and signals CheckChanges
	config.Events.SubscribeAll(func(event events.Event) {
		switch event.Model.(type) {
		case *sitedb.GlucoseReading, *sitedb.DeviceReport, *alarmsdb.Snooze:
		default:
			return
		}
		checker.pendingLock.Lock()
		checker.pending[event.SiteID] = true
		if _, reading := event.Model.(*sitedb.GlucoseReading); reading {
			now, at := checker.now().UnixMilli(), checker.arriving[event.SiteID]
			if now-at[1] >= settle.Milliseconds() {
				at[0] = now
			}
			checker.arriving[event.SiteID] = [2]int64{at[0], now}
		}
		checker.pendingLock.Unlock()
		select {
		case checker.changed <- struct{}{}:
		default: // a check of the changes is already due
		}
	})
	return checker
}

// SetClock gives the checker a clock other than the real one, as a test that moves its own time does. Set it before
// the checker checks.
func (c *Checker) SetClock(now func() time.Time) { c.now = now }

// WaitForPushes waits for the pushes the checks started, which no check waits for, as a test does before it reads them
func (c *Checker) WaitForPushes() { c.pushing.Wait() }

// CheckChanges checks the sites whose readings or device statuses changed, or whose alarms were snoozed, as soon as
// each change is published, not at the next CheckAlarmsOfNewReadings: an alarm starts with the reading that sets it
// off, and a snoozed alarm stops alerting on the identity's other clients, and stops its pushes, at once. Changes
// published during a check make one more check. A check that runs when ctx is done finishes. It returns when ctx is
// done.
func (c *Checker) CheckChanges(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.changed:
		}
		jobCtx := aslog.NewJob(context.WithoutCancel(ctx), "CheckAlarmsOfChanges")
		if err := c.Check(jobCtx, false); err != nil {
			slog.ErrorContext(jobCtx, "cannot check the alarms of a change", "error", err)
		}
	}
}

// Check checks the sites whose readings changed or whose alarms were snoozed and, with all, every live site with an
// alarm turned on and every site with a machine not at rest, as one whose alarms were turned off, or that is no longer
// live, is checked so its machines go to rest
func (c *Checker) Check(ctx context.Context, all bool) error {
	c.stopLock.Lock()
	stopped := c.stopped
	c.stopLock.Unlock()
	if stopped {
		return nil
	}
	c.pendingLock.Lock()
	sites := c.pending
	c.pending = map[string]bool{}
	c.pendingLock.Unlock()

	c.checkLock.Lock()
	defer c.checkLock.Unlock()
	if all {
		withAlarms, err := c.controlDB.Queries.GetSiteIDsWithAlarms(ctx)
		if err != nil {
			return err
		}
		moving, err := c.controlDB.Alarms.Queries.SitesWithMachinesOn(ctx)
		if err != nil {
			return err
		}
		for _, siteID := range append(withAlarms, moving...) {
			sites[siteID] = true
		}
	}
	// The sites are checked a core each at a time, as a site's check is mostly its rules and its own DB. Their
	// writes to the alarms DB take turns.
	var errsLock sync.Mutex
	var errs []error
	var group errgroup.Group
	group.SetLimit(runtime.GOMAXPROCS(0))
	for siteID := range sites {
		group.Go(func() error {
			err := c.checkSite(aslog.WithSite(ctx, siteID), siteID, c.now().UnixMilli())
			errsLock.Lock()
			defer errsLock.Unlock()
			errs = append(errs, err)
			return nil
		})
	}
	_ = group.Wait()
	return errors.Join(errs...)
}

// held is whether a check at now, in ms, of a site whose newest reading is of newest holds the site's alarms of the
// readings as they are: the reading is older than staleAfter, and readings of the site are arriving, so it may be the
// first of a backlog whose newer readings are not written yet. A site held is checked again by the next
// CheckAlarmsOfNewReadings, until its readings stop arriving for settle: then an alarm starts on an old reading that
// has none newer, as before. A newest reading that is not old is never held, so a reading of now is checked at once.
func (c *Checker) held(siteID string, now, newest int64) bool {
	c.pendingLock.Lock()
	defer c.pendingLock.Unlock()
	at, arriving := c.arriving[siteID]
	if arriving && now-at[1] >= settle.Milliseconds() {
		delete(c.arriving, siteID)
		arriving = false
	}
	if !arriving || now-newest <= staleAfter.Milliseconds() || now-at[0] >= maxHold.Milliseconds() {
		return false
	}
	c.pending[siteID] = true
	return true
}

// person is what a check asks of an identity before it writes: its alarms turned on, their rules, whether its
// urgent alarms wake its snoozes, and whether its alarms are pushed
type person struct {
	on         []alarms.Alarm
	active     map[alarms.Type]bool
	wakeUrgent bool
	push       bool
	// reading is the site's newest glucose reading, in mg/dL, if it has one, and units those its alarms are said in
	// (settings.ContextSettings.GetAlarmUnits)
	reading *float64
	units   consts.Units
	// readingMinutes is how many minutes old the reading is, if it is older than staleAfter
	readingMinutes int64
	// held is that the site's alarms of the readings stay as they are (Checker.held)
	held bool
}

// says gives a push the identity's alarm units and, for an alarm of glucose, the reading that set it off, repeated it or
// cleared it, with how old it is if it is old
func (p person) says(push *db.AlarmPush) {
	push.Units = p.units
	if t := push.Notification.Type; t != alarms.NoData && t != alarms.DeviceBattery {
		push.ReadingMgdl, push.ReadingMinutes = p.reading, p.readingMinutes
	}
}

// changed is what a check wrote for an identity, published and pushed once it is committed
type changed struct {
	identityID  int64
	transitions []alarms.AlarmTransition
	machines    alarms.Machines
	checked     alarms.Checked
	pushes      []db.AlarmPush
}

// checkSite checks the alarms of a site at now, in ms. The rules of each enabled identity with an alarm on are asked of
// one series first, so the write does not wait on it. Then, if a step changes a machine, one write transaction of the
// alarms DB reads every machine of the site, steps each identity's, and writes the transitions, which are published,
// and their pushes sent, once it commits. An identity that is disabled or gone, or of a site that is not live, has its alarms moved to inactive, with
// no push.
func (c *Checker) checkSite(ctx context.Context, siteID string, now int64) error {
	people, skipped, err := map[int64]person{}, map[int64]bool{}, error(nil)
	// A site that is not live has no people, so its machines go to rest. One live whose DB is not open is an error
	// that wraps ErrSiteNotFound, and is not stepped.
	siteDB, site, siteErr := c.controlDB.GetSite(ctx, siteID)
	if siteErr != nil && siteErr != db.ErrSiteNotFound { //nolint:errorlint
		return siteErr
	}
	if siteErr == nil {
		identities, identitiesErr := c.controlDB.Queries.AllSiteIdentities(ctx, controldb.AllSiteIdentitiesParams{SiteID: siteID})
		if identitiesErr != nil {
			return identitiesErr
		}
		people, skipped, err = c.people(ctx, siteDB, site, identities, now)
	}

	// step steps every machine of the site, as q reads them, and writes the changes with q if write
	var changes []changed
	step := func(q *alarmsdb.Queries, write bool) error {
		changes = nil
		rows, err := db.ReadMachines(ctx, q, siteID)
		if err != nil {
			return err
		}
		ids := map[int64]bool{}
		for id := range people {
			ids[id] = true
		}
		for id := range rows.Alarms {
			ids[id] = true
		}
		for id := range rows.Snoozes {
			ids[id] = true
		}
		for id := range ids {
			if skipped[id] {
				continue
			}
			p, enabled := people[id]
			before := rows.Of(id)
			r, err := alarms.Step(before, alarms.Input{Alarms: p.on, Active: p.active, Now: now, WakeUrgent: p.wakeUrgent, Silent: !enabled, Held: p.held})
			if err != nil {
				return err
			}
			if len(r.AlarmTransitions) == 0 && len(r.SnoozeTransitions) == 0 {
				continue
			} else if !write {
				changes = append(changes, changed{identityID: id})
				continue
			}
			_, pushes, err := db.WriteStep(ctx, q, siteID, id, rows, r)
			if err != nil {
				return err
			} else if !p.push {
				pushes = nil // the identity turned its alarm pushes off, so its transitions record no sends
			}
			for i := range pushes {
				p.says(&pushes[i])
			}
			changes = append(changes, changed{identityID: id, transitions: r.AlarmTransitions, machines: r.Machines, pushes: pushes,
				checked: alarms.Checked{IdentityID: id, Notifications: r.Notifications, Alerting: r.Alerting, WasAlerting: alerting(before)}})
		}
		return nil
	}
	// Most checks change nothing, so the machines are first stepped with no write transaction, which would make the
	// other writes of the alarms DB wait
	if stepErr := step(c.controlDB.Alarms.Queries, false); stepErr != nil || len(changes) == 0 {
		return errors.Join(err, stepErr)
	}
	err = errors.Join(err, c.controlDB.WriteAlarms(ctx, func(q *alarmsdb.Queries) error { return step(q, true) }))
	if err != nil {
		return err
	}
	var pushes []db.AlarmPush
	for _, change := range changes {
		c.publish(ctx, siteID, change, now)
		pushes = append(pushes, change.pushes...)
	}
	c.send(ctx, siteID, pushes)
	return nil
}

// people are the enabled identities of a site with their alarms and rules at now, by identity, and those whose rules
// cannot be asked, which are not stepped. The site's settings are read once, each identity's over them, and the
// series once, only if an alarm is on.
func (c *Checker) people(ctx context.Context, siteDB *db.SiteDB, site *controldb.Site, identities []*controldb.SiteIdentity, now int64) (map[int64]person, map[int64]bool, error) {
	people, skipped, ofSite := map[int64]person{}, map[int64]bool{}, settings.NewContextSettings(site, nil)
	var series *sugarql.Series
	var reading *float64
	var held bool
	var readingMinutes int64
	var errs []error
	for _, identity := range identities {
		if !identity.Enabled {
			continue
		}
		ofIdentity := *ofSite
		ofIdentity.Identity = settings.SettingsFromJSON(identity.SettingsJson)
		values := ofIdentity.Values()
		p := person{on: alarms.FromSettings(values), wakeUrgent: values.Alarms.WakeUrgent.Enabled, push: values.Notifications.Enabled, units: ofIdentity.GetAlarmUnits(identity.Client)}
		if len(p.on) > 0 {
			if series == nil {
				series = siteseries.Last(ctx, siteDB.Queries(), seriesLength, time.UnixMilli(now), time.UTC)
				if points := series.Points(sugarql.GlucoseReading); len(points) > 0 {
					newest := points[len(points)-1]
					reading, held = &newest.Value, c.held(site.ID, now, newest.At.UnixMilli())
					if age := time.UnixMilli(now).Sub(newest.At); age > staleAfter {
						readingMinutes = int64(age / time.Minute)
					}
				}
			}
			p.reading, p.held, p.readingMinutes = reading, held, readingMinutes
			var err error
			if p.active, err = alarms.Rules(p.on, series, now); err != nil {
				skipped[identity.ID] = true
				errs = append(errs, err)
				continue
			}
		}
		people[identity.ID] = p
	}
	return people, skipped, errors.Join(errs...)
}

// publish sends a committed change of an identity's alarms: each alarm as the alarms collection has it, created as it
// becomes active, updated as it changes state, and deleted as it becomes inactive, with the logs DB's events of the
// first and last; and, for the Nightscout socket, the alarm event of its notifications and alerting alarms
func (c *Checker) publish(ctx context.Context, siteID string, change changed, now int64) {
	for _, tr := range change.transitions {
		alarm := &db.IdentityAlarm{IdentityID: change.identityID, Type: tr.Type, State: tr.To}
		if snooze := change.machines.Snoozes[tr.Type]; snooze.State == alarms.Asleep {
			alarm.SnoozedUntil = &snooze.Until
		}
		switch {
		case tr.From == alarms.Inactive:
			c.events.Publish(siteID, events.ModelChange(siteID, events.Created, alarm))
			c.controlDB.Logs.AlarmCreatedEvent(ctx, siteID, change.identityID, string(tr.Type))
		case tr.To == alarms.Inactive:
			c.events.Publish(siteID, events.ModelChange(siteID, events.Deleted, alarm))
			c.controlDB.Logs.AlarmDeletedEvent(ctx, siteID, change.identityID, string(tr.Type))
		case tr.From != tr.To:
			c.events.Publish(siteID, events.ModelChange(siteID, events.Updated, alarm))
		}
	}
	checked := change.checked
	if len(checked.Notifications) > 0 || !slices.Equal(checked.Alerting, checked.WasAlerting) {
		c.events.Publish(siteID, events.Event{Name: events.Alarm, SiteID: siteID, Attributes: checked, StartedAt: time.UnixMilli(now)})
	}
}

// alerting are the alarms of machines that are alerting, as alarms.Types orders them
func alerting(m alarms.Machines) []alarms.Type {
	var types []alarms.Type
	for _, t := range alarms.Types {
		if m.Alarms[t].State == alarms.Alerting {
			types = append(types, t)
		}
	}
	return types
}
