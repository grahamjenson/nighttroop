// Package check_alarms moves each identity's alarm and snooze machines (docs/alarms.md) as soon as something can
// change them: an event of a write marks the site, a worker checks it at once, and a timer marks it again at its next
// deadline. It writes each check's transitions in one transaction, then publishes them and sends their pushes.
package check_alarms

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/events"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/aslog"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/settings"
	"nighttroop.t1d.nz/utils/siteseries"
	"nighttroop.t1d.nz/utils/sugarql"
)

const (
	// seriesLength is how long before now the series a check asks its rules of is: twice the longest alarm, so an
	// alarm that waits its longest is known for as long again after the newest reading
	seriesLength = 2 * settings.MaxAlarmMinutes * time.Minute
	// recheck is the longest a site with an alarm on waits for its next check, as a rule such as no data becomes true
	// with no new data, and the longest a failed check waits to be tried again
	recheck = time.Minute
	// workers is how many sites are checked at once
	workers = 4
)

type Checker struct {
	controlDB *db.ControlDB
	config    *config.ServerConfig
	events    *events.SiteBus
	now       func() time.Time
	queue     *queue

	// working are the workers that check the queue's sites, until it is stopped
	working sync.WaitGroup
	// pushing are the checks' alarm pushes still being sent, which no check waits for
	pushing sync.WaitGroup
	// pushLocks has a *sync.Mutex for each site that pushed, held while one check's pushes are sent
	pushLocks sync.Map
}

// NewChecker is a checker that marks a site due a check as a write can change its alarms: a glucose reading, a device
// status, a snooze, a change of settings, or an identity turned on or off
func NewChecker(config *config.ServerConfig, controlDB *db.ControlDB) *Checker {
	checker := &Checker{controlDB: controlDB, config: config, events: config.Events, now: time.Now, queue: newQueue()}
	// A handler must not block its publisher, so it only marks the site
	config.Events.SubscribeAll(func(event events.Event) {
		switch event.Model.(type) {
		case *sitedb.GlucoseReading, *sitedb.DeviceReport, *sitedb.Snooze, *sitemodels.Settings, *sitemodels.UserIdentity:
			checker.queue.mark(event.SiteID)
		}
	})
	return checker
}

// Start starts the workers, and marks each site with an alarm on, as no timer is kept over a restart
func (c *Checker) Start(ctx context.Context) {
	for range workers {
		c.working.Go(func() {
			for {
				siteID, ok := c.queue.next(true)
				if !ok {
					return
				}
				c.check(ctx, siteID)
			}
		})
	}
	if err := c.markAll(ctx); err != nil {
		slog.ErrorContext(ctx, "Cannot find the sites with alarms to check", "error", err)
	}
}

// Stop stops the timers and the workers, and waits for the checks and pushes running
func (c *Checker) Stop() {
	c.queue.stop()
	c.working.Wait()
	c.pushing.Wait()
}

// CheckAll marks each site with an alarm on, then checks every site due here, and waits for their pushes. A test runs
// it in place of the workers, so what it asserts follows the checks.
func (c *Checker) CheckAll(ctx context.Context) error {
	err := c.markAll(ctx)
	for {
		siteID, ok := c.queue.next(false)
		if !ok {
			break
		}
		err = errors.Join(err, c.check(ctx, siteID))
	}
	c.pushing.Wait()
	return err
}

func (c *Checker) markAll(ctx context.Context) error {
	sites, err := c.controlDB.Queries.GetSiteIDsWithAlarms(ctx)
	for _, siteID := range sites {
		c.queue.mark(siteID)
	}
	return err
}

// check checks a site the queue gave, then sets its timer to its next deadline, or to a minute on, after a failure,
// to try again
func (c *Checker) check(ctx context.Context, siteID string) error {
	defer c.queue.done(siteID)
	ctx = aslog.WithSite(ctx, siteID)
	now := c.now()
	deadline, err := c.CheckSite(ctx, siteID, now.UnixMilli())
	if err != nil {
		slog.ErrorContext(ctx, "A site's alarms cannot be checked", "error", err)
		deadline = now.Add(recheck).UnixMilli()
	}
	when := time.Time{}
	if deadline != 0 {
		when = time.UnixMilli(deadline)
	}
	c.queue.at(siteID, when, now)
	return err
}

// person is what a check asks of an identity before it writes: its alarms turned on, their rules, and whether its
// urgent alarms wake its snoozes
type person struct {
	on         []alarms.Alarm
	active     map[alarms.Type]bool
	wakeUrgent bool
}

// changed is what a check wrote for an identity, published and pushed once it is committed
type changed struct {
	identityID  int64
	transitions []alarms.AlarmTransition
	machines    alarms.Machines
	checked     alarms.Checked
	pushes      []db.AlarmPush
}

// CheckSite checks the alarms of a site at now, in ms, and is its next deadline, or 0 for none. The rules of each
// enabled identity with an alarm on are asked of one series first, so the write does not wait on it. Then one write
// transaction reads every machine of the site, steps each identity's, and writes the transitions, which are published,
// and their pushes sent, once it commits. An identity that is disabled or gone has its alarms moved to inactive, with
// no push.
func (c *Checker) CheckSite(ctx context.Context, siteID string, now int64) (int64, error) {
	siteDB, site, err := c.controlDB.GetSite(ctx, siteID)
	if err != nil || site == nil || siteDB == nil {
		return 0, err
	}
	identities, err := c.controlDB.Queries.AllSiteIdentities(ctx, controldb.AllSiteIdentitiesParams{SiteID: siteID})
	if err != nil {
		return 0, err
	}
	people, skipped, err := c.people(ctx, siteDB, site, identities, now)
	var deadline int64
	for _, p := range people {
		if len(p.on) > 0 {
			deadline = time.UnixMilli(now).Add(recheck).UnixMilli()
		}
	}

	var changes []changed
	err = errors.Join(err, siteDB.Write(ctx, func(q *sitedb.Queries) error {
		rows, err := db.ReadMachines(ctx, q)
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
			r, err := alarms.Step(before, alarms.Input{Alarms: p.on, Active: p.active, Now: now, WakeUrgent: p.wakeUrgent, Silent: !enabled})
			if err != nil {
				return err
			}
			deadline = earliestOf(deadline, r.Deadline)
			if len(r.AlarmTransitions) == 0 && len(r.SnoozeTransitions) == 0 {
				continue
			}
			_, pushes, err := db.WriteStep(ctx, q, siteID, id, rows, r)
			if err != nil {
				return err
			}
			changes = append(changes, changed{identityID: id, transitions: r.AlarmTransitions, machines: r.Machines, pushes: pushes,
				checked: alarms.Checked{IdentityID: id, Notifications: r.Notifications, Alerting: r.Alerting, WasAlerting: alerting(before)}})
		}
		return nil
	}))
	if err != nil {
		return deadline, err
	}
	var pushes []db.AlarmPush
	for _, change := range changes {
		c.publish(ctx, siteID, change, now)
		pushes = append(pushes, change.pushes...)
	}
	c.push(ctx, siteID, pushes)
	return deadline, nil
}

// people are the enabled identities of a site with their alarms and rules at now, by identity, and those whose rules
// cannot be asked, which are not stepped. The site's settings are read once, each identity's over them, and the
// series once, only if an alarm is on.
func (c *Checker) people(ctx context.Context, siteDB *db.SiteDB, site *controldb.Site, identities []*controldb.SiteIdentity, now int64) (map[int64]person, map[int64]bool, error) {
	people, skipped, ofSite := map[int64]person{}, map[int64]bool{}, settings.NewContextSettings(site, nil)
	var series *sugarql.Series
	var errs []error
	for _, identity := range identities {
		if !identity.Enabled {
			continue
		}
		ofIdentity := *ofSite
		ofIdentity.Identity = settings.SettingsFromJSON(identity.SettingsJson)
		values := ofIdentity.Values()
		p := person{on: alarms.FromSettings(values), wakeUrgent: values.Alarms.WakeUrgent.Enabled}
		if len(p.on) > 0 {
			if series == nil {
				series = siteseries.Last(ctx, siteDB.Queries(), seriesLength, time.UnixMilli(now), time.UTC)
			}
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

// earliestOf is the earlier of two times, where 0 is none
func earliestOf(a, b int64) int64 {
	if a == 0 || (b != 0 && b < a) {
		return b
	}
	return a
}
