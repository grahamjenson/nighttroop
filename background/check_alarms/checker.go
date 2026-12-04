// Package check_alarms moves each identity's alarm and snooze machines (docs/alarms.md) as soon as something can
// change them: an event of a write marks the site, a worker checks it at once, and a timer marks it again at its next
// deadline. A sweep each minute marks every site with an alarm on, or a machine not at rest, so a lost event, a failed
// check or a rule that becomes true with no new data (no data) waits at most a minute. It writes each check's
// transitions in one transaction of the alarms DB, then publishes them and sends their pushes.
package check_alarms

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"nighttroop.t1d.nz/background/cron"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/events"
	"nighttroop.t1d.nz/data/sql/alarmsdb"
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
	// sweep is how often every site with an alarm on, or a machine not at rest, is marked
	sweep = time.Minute
	// lateAfter is how long a site can wait for its check before the sweep warns of it: two sweeps
	lateAfter = 2 * sweep
	// checkTimeout is the longest one check runs, so a stuck one does not hold its worker
	checkTimeout = 30 * time.Second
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
		case *sitedb.GlucoseReading, *sitedb.DeviceReport, *alarmsdb.Snooze, *sitemodels.Settings, *sitemodels.UserIdentity:
			checker.queue.mark(event.SiteID)
		}
	})
	return checker
}

// SetupCron adds the sweep, which marks each site to check each minute and warns of those waiting too long, and the
// trim of the transitions older than db.TransitionDays
func (c *Checker) SetupCron(jobs cron.CronScheduler) {
	jobs.AddFunc("SweepAlarms", fmt.Sprintf("@every %s", sweep), c.Sweep)
	jobs.AddFunc("TrimAlarmTransitions", fmt.Sprintf("@every %ds", c.config.UpkeepIntervalInSeconds), func(ctx context.Context) error {
		_, err := c.controlDB.TrimAlarmTransitions(ctx, c.now())
		return err
	})
}

// Sweep marks each site to check, and warns of the sites marked more than lateAfter ago and not yet checked, as their
// alarms are late: the workers are stuck or too few
func (c *Checker) Sweep(ctx context.Context) error {
	if late := c.queue.waiting(time.Now().Add(-lateAfter)); len(late) > 0 {
		slog.WarnContext(ctx, "Sites have waited too long for their alarms to be checked", "sites", len(late), "first", late[0], "after", lateAfter)
	}
	return c.markAll(ctx)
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

// markAll marks each live site with an alarm turned on, from the control DB, and each site with a machine not at
// rest, from the alarms DB: one that is no longer live, or whose alarms were turned off while one was active, is
// checked so its machines go to rest. No site DB is opened to find them.
func (c *Checker) markAll(ctx context.Context) error {
	on, err := c.controlDB.Queries.GetSiteIDsWithAlarms(ctx)
	moving, movingErr := c.controlDB.Alarms.Queries.SitesWithMachinesOn(ctx)
	for _, siteID := range append(on, moving...) {
		c.queue.mark(siteID)
	}
	return errors.Join(err, movingErr)
}

// check checks a site the queue gave, for at most checkTimeout, then sets its timer to its next deadline. A check that
// fails, or panics, is logged, and the next sweep marks the site again.
func (c *Checker) check(ctx context.Context, siteID string) (err error) {
	defer c.queue.done(siteID)
	ctx = aslog.WithSite(ctx, siteID)
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("the check of site %s panicked: %v", siteID, r)
			slog.ErrorContext(ctx, "A site's alarm check panicked", "panic", r, "stack", string(debug.Stack()))
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	now := c.now()
	deadline, err := c.CheckSite(ctx, siteID, now.UnixMilli())
	if err != nil {
		slog.ErrorContext(ctx, "A site's alarms cannot be checked", "error", err)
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
// transaction of the alarms DB reads every machine of the site, steps each identity's, and writes the transitions,
// which are published, and their pushes sent, once it commits. An identity that is disabled or gone, or of a site that
// is not live, has its alarms moved to inactive, with no push.
func (c *Checker) CheckSite(ctx context.Context, siteID string, now int64) (int64, error) {
	people, skipped, err := map[int64]person{}, map[int64]bool{}, error(nil)
	if _, live := c.controlDB.Queries.GetSite(ctx, controldb.GetSiteParams{ID: siteID}); !errors.Is(live, sql.ErrNoRows) {
		siteDB, site, err := c.controlDB.GetSite(ctx, siteID)
		if err != nil {
			return 0, err
		}
		identities, err := c.controlDB.Queries.AllSiteIdentities(ctx, controldb.AllSiteIdentitiesParams{SiteID: siteID})
		if err != nil {
			return 0, err
		}
		people, skipped, err = c.people(ctx, siteDB, site, identities, now)
	}

	var deadline int64
	var changes []changed
	err = errors.Join(err, c.controlDB.WriteAlarms(ctx, func(q *alarmsdb.Queries) error {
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
