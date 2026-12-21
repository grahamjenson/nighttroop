package db

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/workflow"
)

// The runner of the workflows (utils/workflow): it steps each workflow that is due, sends each effect that is due by
// the Go function added for it, and gives a workflow the event its YAML names for how an effect went. A workflow is
// stepped by the machine of its kind and version, so a workflow started by an older version ends by it.

// WorkflowKind is a workflow's machine as the runner steps it, whatever its context. Step steps a workflow's row as it
// was just read, and is the record of each step that moved it and was kept, the error of each event it deleted, and
// the error that stopped it. A step that ends it in a state that continues starts a workflow of successor.
type WorkflowKind interface {
	Definition() *workflow.Definition
	Step(ctx context.Context, db *workflowdb.DB, row *workflowdb.Workflow, now int64, kept RecordsKept, successor WorkflowKind) (moved []WorkflowMoved, dropped []error, err error)
	// start starts a workflow of a thing with a context in JSON, in a transaction, as one that goes on from another
	start(ctx context.Context, q *workflowdb.Queries, of WorkflowOf, contextJSON []byte, at int64) (string, error)
}

type workflowKind[C any] struct{ m *workflow.Machine[C] }

func (k workflowKind[C]) Definition() *workflow.Definition { return k.m.Definition }

func (k workflowKind[C]) Step(ctx context.Context, db *workflowdb.DB, row *workflowdb.Workflow, now int64, kept RecordsKept, successor WorkflowKind) ([]WorkflowMoved, []error, error) {
	return stepWorkflow(ctx, db, k.m, row, now, kept, successor)
}

func (k workflowKind[C]) start(ctx context.Context, q *workflowdb.Queries, of WorkflowOf, contextJSON []byte, at int64) (string, error) {
	var c C
	if err := json.Unmarshal(contextJSON, &c); err != nil {
		return "", err
	}
	return startWorkflow(ctx, q, k.m, of, c, at)
}

// KindOf is a machine as the runner steps it
func KindOf[C any](m *workflow.Machine[C]) WorkflowKind { return workflowKind[C]{m} }

// WorkflowEffect is an effect to send: its workflow, what the workflow is of, its name, key and payload, and which try
// this is, from 1
type WorkflowEffect struct {
	WorkflowID string
	Of         WorkflowOf
	Name       string
	Key        string
	Payload    json.RawMessage
	Try        int
}

// SendEffect sends an effect, and is what it sent, which the effect's sent event carries.
//
// An effect is sent at least one time, not one time only: a send that the server stopped before it was kept, or that
// ran out of its time after the other side took it, is sent again. So a sender must be safe to call again: it gives
// what it sends the effect's key, which is the same each time, or it first reads if the effect is still to be done, as
// an alarm's push reads that the alarm is still true and not snoozed.
//
// ctx ends after the kind's send timeout (EffectTimeout unless SetSendTimeout), and a sender must return when it does.
// An error is tried again after the next of EffectWaits, until the effect's tries are used or it expires: that is what
// an error that is not an EffectError means, as most failures of a push pass. A sender that knows more returns an
// EffectError: Permanent to give up now, or After to wait at least what the other side said.
type SendEffect func(ctx context.Context, effect WorkflowEffect) (any, error)

// EffectError is an effect that was not sent, and what the runner does about it
type EffectError struct {
	Err error
	// Permanent is a failure that another try cannot pass, as a device's token that is gone: the effect fails now
	Permanent bool
	// After is the least time to the next try, as a service's Retry-After, if longer than the next of EffectWaits
	After time.Duration
}

func (e *EffectError) Error() string { return e.Err.Error() }
func (e *EffectError) Unwrap() error { return e.Err }

// MovedFunc is told of a step that moved a workflow, once the step is kept (WorkflowMoved). It is for what is not part
// of the workflow, as an event in the logs: it is called one time, after the step's transaction, and never again, so
// the server stopping before it is called loses it. What must be done is an effect of the YAML, which is tried until
// it is sent. A workflow's start is not a step of the runner, so it is not told of it.
type MovedFunc func(ctx context.Context, moved WorkflowMoved)

// WorkflowMoved is a step that moved a workflow and was kept: the workflow, what it is of, the step's record (its
// input, its moves with the details of each task, and its effects), and the workflow's context after it, as JSON
type WorkflowMoved struct {
	ID      string
	Of      WorkflowOf
	Record  workflow.Record
	Context json.RawMessage
}

// WorkflowRunner steps the workflows of the kinds added to it, and sends their effects
type WorkflowRunner struct {
	db    *workflowdb.DB
	kinds map[string]*runnerKind
	// Clock, if set, is read for the time of each send: what it expires by, when it was sent, and when it is tried
	// next. The server sets it. With none, each send of a run is at the run's now, as a test with its own times needs.
	Clock func() int64
	// RecordsKept, if set, is how many records each workflow of a site keeps. The server sets it.
	RecordsKept RecordsKept
	// locks are each held while its workflow is stepped, and sending while a workflow's effects are sent, so the cron
	// and a request do not send one effect twice at once. A send holds no lock of another workflow, or of a step.
	locks, sending keyLocks
	// kept are each held from when an effect's sender is called until how the send went is kept (afterKept)
	kept keyLocks
	// slots are the sends of the runs at one time, and inFlight those sends, for Wait
	slots    chan struct{}
	inFlight sync.WaitGroup
	// keeping is held for each write of how a send went: the sends that end at one time take turns here, which is
	// far faster than each waiting on the DB's write lock
	keeping sync.Mutex
	// health is what the last run that ended counted as late (workflow_health.go)
	health atomic.Pointer[WorkflowHealth]
}

type runnerKind struct {
	kind WorkflowKind
	send map[string]SendEffect
	// timeout is how long a send of one of its effects has, EffectTimeout if 0
	timeout time.Duration
	// limit, if set, holds a place for each send of its effects now, so at most its size are sent at one time
	limit chan struct{}
	// moved are told of each step that moved one of its workflows (OnMoved)
	moved []MovedFunc
}

// keyLocks are a lock for each key, kept only while it is held or waited for
type keyLocks struct {
	mu    sync.Mutex
	locks map[string]*keyLock
}

type keyLock struct {
	sync.Mutex
	users int
}

// lock waits for a key's lock, and is the unlock
func (l *keyLocks) lock(key string) (unlock func()) {
	unlock, _ = l.take(key, true)
	return unlock
}

// tryLock takes a key's lock if nothing holds or waits for it, and is the unlock, or false
func (l *keyLocks) tryLock(key string) (unlock func(), ok bool) { return l.take(key, false) }

func (l *keyLocks) take(key string, wait bool) (unlock func(), ok bool) {
	l.mu.Lock()
	if l.locks == nil {
		l.locks = map[string]*keyLock{}
	}
	k := l.locks[key]
	if k != nil && !wait {
		l.mu.Unlock() // a lock that is kept is held or waited for
		return nil, false
	} else if k == nil {
		k = &keyLock{}
		l.locks[key] = k
	}
	k.users++
	l.mu.Unlock()
	k.Lock()
	return func() {
		k.Unlock()
		l.mu.Lock()
		defer l.mu.Unlock()
		if k.users--; k.users == 0 {
			delete(l.locks, key)
		}
	}, true
}

// EffectWaits are the waits after each failed try of an effect, the last for each try after
var EffectWaits = []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute, 30 * time.Minute, time.Hour}

// MaxWorkflowRun is how many due workflows a run reads at a time, of which it steps each one, and how many effects it
// sends at most each round, and runRounds how many rounds a run makes, so an effect's event is stepped, and that
// step's effects sent, in one run
const (
	MaxWorkflowRun = 500
	runRounds      = 4
	maxEffectError = 512
	// MaxSending is how many workflows the runs send effects of at one time, as an alarm check's pushes
	// (check_alarms maxSending): one sender that does not answer delays no other workflow until this many do not
	MaxSending = 32
	// EffectTimeout is how long one send has, if its kind has no other (SetSendTimeout): as an alarm's push, two sends
	// that the push service does not answer (push.DefaultAPNs has 10 seconds for each). After it the try failed.
	EffectTimeout = 20 * time.Second
)

// maxColumn is the most characters a column of the workflow DB holds, as its schema says (z_limits.go)
func maxColumn(table, field string) int {
	limit, _ := workflowdb.ColumnLimitOf(table, field)
	return limit.MaxLength
}

// maxRunWait is how long a run starts sends for and waits for them: a send that takes longer goes on after the run
// returns, so the next run is not late for it. With EffectTimeout it is less than the minute that a stop of the
// server waits for a job (background stopCronTimeout).
var maxRunWait = 30 * time.Second

// NewWorkflowRunner is a runner of the workflows in db, with no kinds
func NewWorkflowRunner(db *workflowdb.DB) *WorkflowRunner {
	r := &WorkflowRunner{db: db, kinds: map[string]*runnerKind{}, slots: make(chan struct{}, MaxSending)}
	r.health.Store(&WorkflowHealth{RanAt: time.Now().UnixMilli()})
	return r
}

// SetSendTimeout gives each send of a kind that was added a time other than EffectTimeout, as an upload needs
func (r *WorkflowRunner) SetSendTimeout(kind WorkflowKind, timeout time.Duration) {
	r.set(kind, func(k *runnerKind) { k.timeout = timeout })
}

// SetSendLimit lets the runner send at most n effects of a kind that was added at one time, as syncs that each take
// seconds would take all of the MaxSending places, and other workflows' effects would wait. An effect that has no
// place is not tried: it is sent at a later run.
func (r *WorkflowRunner) SetSendLimit(kind WorkflowKind, n int) {
	r.set(kind, func(k *runnerKind) { k.limit = make(chan struct{}, max(n, 1)) })
}

// OnMoved has the runner call moved after each step of a workflow of a kind that was added moves it and is kept, by
// a run or by RunWorkflow. It is called after the workflow's lock is let go, one time for each step, in their order.
func (r *WorkflowRunner) OnMoved(kind WorkflowKind, moved MovedFunc) {
	r.set(kind, func(k *runnerKind) { k.moved = append(k.moved, moved) })
}

// set changes a kind that was added. It does nothing for a kind that was not, as one that Add refused, whose error
// its caller has: such a kind stays not added, so its workflows are not run.
func (r *WorkflowRunner) set(kind WorkflowKind, change func(k *runnerKind)) {
	d := kind.Definition()
	if k := r.kinds[kindKey(d.Name, int64(d.Version))]; k != nil {
		change(k)
	}
}

// Wait waits for the sends that went on after their run returned, at most timeout, and is whether all ended. The
// server calls it as it stops, after the job, so a send that ends in time is kept before the DBs close.
func (r *WorkflowRunner) Wait(timeout time.Duration) bool {
	done := make(chan struct{})
	go func() { r.inFlight.Wait(); close(done) }()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

// at is the time of a send in a run that started at now
func (r *WorkflowRunner) at(now int64) int64 {
	if r.Clock != nil {
		return r.Clock()
	}
	return now
}

func kindKey(name string, version int64) string { return fmt.Sprintf("%s.%d", name, version) }

// Add adds a kind, with a sender of each effect its YAML declares. It is an error if an effect has no sender, a sender
// has no effect, or the kind's version was added.
func (r *WorkflowRunner) Add(kind WorkflowKind, send map[string]SendEffect) error {
	d := kind.Definition()
	key := kindKey(d.Name, int64(d.Version))
	if _, ok := r.kinds[key]; ok {
		return fmt.Errorf("workflow %s version %d is added", d.Name, d.Version)
	}
	for name := range d.Effects {
		if send[name] == nil {
			return fmt.Errorf("workflow %s: effect %s has no sender", d.Name, name)
		}
	}
	for name := range send {
		if d.Effects[name] == nil {
			return fmt.Errorf("workflow %s: %s is not one of its effects", d.Name, name)
		}
	}
	r.kinds[key] = &runnerKind{kind: kind, send: send}
	return nil
}

func (r *WorkflowRunner) lock(id string) func() { return r.locks.lock(id) }

func keptKey(workflowID, effectKey string) string { return workflowID + "/" + effectKey }

// afterKept waits until the runner has kept how the send of an effect went, if a send of it is not yet kept, and is
// the unlock: until it is called, the effect is not sent again. Work that a sender starts and does not wait for calls
// it before it writes the effect's result, as an alarm's push does, so the runner's write, which is of what the sender
// returned, does not take the place of that result. A sender must not call it before it returns.
func (r *WorkflowRunner) afterKept(workflowID, effectKey string) func() {
	return r.kept.lock(keptKey(workflowID, effectKey))
}

// Run steps each workflow that is due, then sends each effect that is due, of every site, in rounds, until no effect
// gave its workflow an event. Each workflow's error is logged, so it stops no other, and is returned with the rest.
// An effect that was not sent is logged and tried again, and is not the run's error: only what the DB refused is.
func (r *WorkflowRunner) Run(ctx context.Context, now int64) error {
	run := r.expireEffects(ctx, now)
	var errs []error
	sends := &sendRun{until: time.Now().Add(maxRunWait)}
	for range runRounds {
		failed, err := r.stepDue(ctx, now, run)
		if err != nil {
			return err
		}
		errs = append(errs, failed...)
		effects, err := r.dueEffects(ctx, r.at(now))
		if err != nil {
			return err
		}
		if !r.sendAll(ctx, effects, now, sends) {
			break
		}
	}
	return errors.Join(append(append(errs, sends.errors()...), r.ran(ctx, r.at(now)))...)
}

// dueEffects are the effects of every site to send now, each workflow's in the order they are sent in, and the
// workflows in the order they start in: first those with the effects that expire soonest, then the oldest
func (r *WorkflowRunner) dueEffects(ctx context.Context, now int64) ([][]*workflowdb.WorkflowEffect, error) {
	urgent, err := r.db.Queries.UrgentWorkflowEffects(ctx, workflowdb.UrgentWorkflowEffectsParams{Now: now, Limit: MaxWorkflowRun})
	if err != nil {
		return nil, err
	}
	oldest, err := r.db.Queries.DueWorkflowEffects(ctx, workflowdb.DueWorkflowEffectsParams{Now: now, Limit: MaxWorkflowRun})
	if err != nil {
		return nil, err
	}
	var groups [][]*workflowdb.WorkflowEffect
	group, seen := map[string]int{}, map[workflowdb.GetWorkflowEffectParams]bool{}
	for _, effect := range append(urgent, oldest...) {
		key := workflowdb.GetWorkflowEffectParams{WorkflowID: effect.WorkflowID, EffectKey: effect.EffectKey}
		if seen[key] {
			continue
		}
		seen[key] = true
		i, ok := group[effect.WorkflowID]
		if !ok {
			i, groups = len(groups), append(groups, nil)
			group[effect.WorkflowID] = i
		}
		groups[i] = append(groups[i], effect)
	}
	for _, effects := range groups {
		slices.SortStableFunc(effects, func(a, b *workflowdb.WorkflowEffect) int {
			return cmp.Or(cmp.Compare(a.NextAttemptAt, b.NextAttemptAt), cmp.Compare(a.EffectKey, b.EffectKey))
		})
	}
	return groups, nil
}

// sendRun is what the sends of one run share: when the run stops starting and waiting for them, the DB's errors, and
// each kind that is not added, which is logged one time
type sendRun struct {
	until   time.Time
	mu      sync.Mutex
	errs    []error
	unknown map[string]bool
}

func (s *sendRun) errors() []error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.errs)
}

// firstOf is whether a kind that is not added is the first of the run, to log it
func (s *sendRun) firstOf(kind string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unknown == nil {
		s.unknown = map[string]bool{}
	}
	first := !s.unknown[kind]
	s.unknown[kind] = true
	return first
}

// sendAll sends the effects of each workflow, MaxSending workflows at a time, and a workflow's effects one at a time
// in their order. It leaves out a workflow whose effects are being sent now, and one that has no place by the time the
// run stops: both are due at the next run. It returns when each is sent or when the run stops waiting, and is whether
// an effect gave its workflow an event by then.
func (r *WorkflowRunner) sendAll(ctx context.Context, groups [][]*workflowdb.WorkflowEffect, now int64, run *sendRun) bool {
	waiting, cancel := context.WithDeadline(ctx, run.until)
	defer cancel()
	var gave atomic.Bool
	var wg sync.WaitGroup
	for _, effects := range groups {
		if waiting.Err() != nil {
			break
		}
		unlock, ok := r.sending.tryLock(effects[0].WorkflowID)
		if !ok {
			continue
		}
		select {
		case r.slots <- struct{}{}:
		case <-waiting.Done():
			unlock()
			continue
		}
		wg.Add(1)
		r.inFlight.Add(1)
		go func() {
			defer func() { unlock(); <-r.slots; r.inFlight.Done(); wg.Done() }()
			for _, effect := range effects {
				event, err := r.send(ctx, effect, now, run)
				if _, failed := errors.AsType[*EffectError](err); err != nil && !failed {
					run.mu.Lock()
					run.errs = append(run.errs, r.logged(ctx, effect.WorkflowID, err))
					run.mu.Unlock()
				}
				if event {
					gave.Store(true)
				}
			}
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-waiting.Done():
		slog.WarnContext(ctx, "Effects of workflows are still being sent as their run ends", "waited", maxRunWait)
	}
	return gave.Load()
}

// workflowRun is what a run did, and logs for each round: how many workflows it stepped, how many events it deleted as
// their step failed, and how many effects it parked as they expired. failed are the workflows whose step failed in the
// run, and causes each cause of a failure in the round, in the order they were found.
type workflowRun struct {
	stepped, dropped, expired int
	failed                    map[string]bool
	causes                    []*runCause
}

// runCause is how many workflows failed by a cause, with the first of them and its error
type runCause struct {
	cause              string
	workflows          int
	workflowID, siteID string
	err                error
}

// note counts a workflow that failed by its error, under what it has in common with the others that did
func (run *workflowRun) note(row *workflowdb.Workflow, id, what string, err error) {
	c := &runCause{cause: what, workflowID: id, err: err}
	if errors.Is(err, errKindNotAdded) {
		c.cause = "it is not added to the runner"
	}
	if row != nil {
		c.cause, c.siteID = fmt.Sprintf("%s version %d: %s", row.Kind, row.Version, c.cause), row.SiteID
	}
	for _, was := range run.causes {
		if was.cause == c.cause {
			c = was
		}
	}
	if c.workflows++; c.workflows == 1 {
		run.causes = append(run.causes, c)
	}
}

// log logs what a round did, if it did something, at info if more than steps, and each cause of a failure one time,
// however many workflows failed by it, with the first of them. It is each cause as an error.
func (run *workflowRun) log(ctx context.Context) (errs []error) {
	failed := 0
	for _, c := range run.causes {
		failed += c.workflows
		slog.ErrorContext(ctx, "Workflows did not run", "cause", c.cause, "workflows", c.workflows, "workflow_id", c.workflowID,
			"site_id", c.siteID, "error", c.err)
		errs = append(errs, fmt.Errorf("%s: %d workflows, the first %s: %w", c.cause, c.workflows, c.workflowID, c.err))
	}
	level := slog.LevelDebug
	if failed+run.dropped+run.expired > 0 {
		level = slog.LevelInfo
	}
	if run.stepped+run.expired+failed > 0 {
		slog.Log(ctx, level, "Workflows ran", "stepped", run.stepped, "failed", failed, "events_dropped", run.dropped, "effects_expired", run.expired)
	}
	run.stepped, run.dropped, run.expired, run.causes = 0, 0, 0, nil
	return errs
}

// stepDue steps each workflow that is due, of every site: those with an event not yet read, the oldest event first,
// then those whose wait has ended, the soonest first. It reads a page of each at a time, after the last one read, so a
// workflow that stays due, as its step failed, hides no other. Each is stepped one time, and one whose step failed
// before in the run is not stepped. It logs what it did, and is each cause of a failure, one for however many
// workflows failed by it.
func (r *WorkflowRunner) stepDue(ctx context.Context, now int64, run *workflowRun) ([]error, error) {
	tried := map[string]bool{}
	try := func(id string) {
		if tried[id] || run.failed[id] {
			return
		}
		tried[id] = true
		row, dropped, err := r.stepRow(ctx, id, now)
		run.stepped++
		run.dropped += len(dropped)
		if len(dropped) > 0 {
			run.note(row, id, "an event was deleted, as its step failed", dropped[0])
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) { // no row is a workflow deleted since it was read, as its site was
			run.failed[id] = true
			run.note(row, id, "a step failed", err)
		}
	}
	for after := int64(0); ; {
		events, err := r.db.Queries.DueWorkflowsByEvent(ctx, workflowdb.DueWorkflowsByEventParams{After: after, Limit: MaxWorkflowRun})
		if err != nil {
			return run.log(ctx), err
		}
		for _, event := range events {
			try(event.WorkflowID)
			after = event.ID
		}
		if len(events) < MaxWorkflowRun {
			break
		}
	}
	for wake, id := int64(0), ""; ; {
		due, err := r.db.Queries.DueWorkflowsByWake(ctx, workflowdb.DueWorkflowsByWakeParams{Now: now, AfterWake: wake, AfterID: id, Limit: MaxWorkflowRun})
		if err != nil {
			return run.log(ctx), err
		}
		for _, row := range due {
			try(row.ID)
			wake, id = *row.WakeAt, row.ID
		}
		if len(due) < MaxWorkflowRun {
			return run.log(ctx), nil
		}
	}
}

// expired is the payload of the failed event of an effect that expired before it was sent
var expired = json.RawMessage(`{"error":"expired"}`)

// expireEffects starts a run: it parks each effect not sent that expired before a try sent it, of every site, so it
// is no more one of the effects to send, and gives its workflow the effect's failed event, one time. An effect that a
// try gave up is parked by that (GiveUpWorkflowEffect), which gives the event, so it is not one of these. What it
// could not park is a cause of the run's first round.
func (r *WorkflowRunner) expireEffects(ctx context.Context, now int64) *workflowRun {
	run := &workflowRun{failed: map[string]bool{}}
	for at, id := int64(0), ""; ; {
		effects, err := r.db.Queries.ExpiredWorkflowEffects(ctx, workflowdb.ExpiredWorkflowEffectsParams{Now: now, AfterAttempt: at, AfterID: id, Limit: MaxWorkflowRun})
		if err != nil {
			run.note(nil, "", "the effects that expired were not read", err)
		}
		for _, effect := range effects {
			at, id = effect.NextAttemptAt, effect.WorkflowID
			row, parked, err := r.expire(ctx, effect, now)
			if err != nil {
				run.note(row, id, "an effect that expired was not parked", err)
			} else if parked {
				run.expired++
			}
		}
		if len(effects) < MaxWorkflowRun {
			return run
		}
	}
}

// expire parks an effect that expired, if it was not sent or parked since it was read, and gives its workflow the
// effect's failed event, in one transaction. A workflow that ended gets none. Nor does an effect with no try left: its
// last try gave the event, in a server before a last try parked the effect.
func (r *WorkflowRunner) expire(ctx context.Context, effect *workflowdb.WorkflowEffect, now int64) (*workflowdb.Workflow, bool, error) {
	defer r.lock(effect.WorkflowID)()
	row, err := r.db.Queries.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: effect.WorkflowID})
	if err != nil {
		return nil, false, notDeleted(err)
	}
	k, err := r.kindOf(row)
	if err != nil {
		return row, false, err
	}
	event := ""
	if def := k.kind.Definition().Effects[effect.Name]; def != nil && int(effect.Attempts) < def.TriesOf() {
		event = def.Failed
	}
	var parked int64
	err = writeWorkflows(ctx, r.db, func(q *workflowdb.Queries) (err error) {
		parked, err = q.ParkWorkflowEffect(ctx, workflowdb.ParkWorkflowEffectParams{WorkflowID: effect.WorkflowID, EffectKey: effect.EffectKey})
		if err != nil || parked == 0 {
			return err
		}
		if err := addEvent(ctx, q, row.ID, event, expired, now); !errors.Is(err, ErrWorkflowEnded) {
			return err
		}
		return nil
	})
	return row, parked > 0 && err == nil, err
}

// RunWorkflow steps one workflow, and sends its effects that are due, until they give it no event, so a request waits
// for what it asked, as an archive. It is each effect's error, after the workflow was stepped by how it went.
func (r *WorkflowRunner) RunWorkflow(ctx context.Context, id string, now int64) error {
	var failed []error
	sends := &sendRun{}
	for range runRounds {
		if err := r.step(ctx, id, now); err != nil {
			return errors.Join(append(failed, err)...)
		}
		effects, err := r.db.Queries.WorkflowDueEffects(ctx, workflowdb.WorkflowDueEffectsParams{WorkflowID: id, Now: r.at(now)})
		if err != nil {
			return err
		}
		if len(effects) == 0 {
			break
		}
		gave := false
		unlock := r.sending.lock(id)
		for _, effect := range effects {
			event, err := r.send(ctx, effect, now, sends)
			if err != nil {
				failed = append(failed, err)
			}
			gave = gave || event
		}
		unlock()
		if !gave {
			break
		}
	}
	return errors.Join(failed...)
}

func (r *WorkflowRunner) logged(ctx context.Context, id string, err error) error {
	if err != nil {
		slog.ErrorContext(ctx, "A workflow did not run", "workflow_id", id, "error", err)
	}
	return err
}

// kindOf is the kind of a workflow's row
func (r *WorkflowRunner) kindOf(row *workflowdb.Workflow) (*runnerKind, error) {
	k := r.kinds[kindKey(row.Kind, row.Version)]
	if k == nil {
		return nil, fmt.Errorf("workflow %s is %s version %d, %w", row.ID, row.Kind, row.Version, errKindNotAdded)
	}
	return k, nil
}

var errKindNotAdded = errors.New("which is not added to the runner")

// newest is the newest version added of a kind, which a workflow of it that continues goes on by
func (r *WorkflowRunner) newest(name string) WorkflowKind {
	var newest WorkflowKind
	for _, k := range r.kinds {
		if d := k.kind.Definition(); d.Name == name && (newest == nil || d.Version > newest.Definition().Version) {
			newest = k.kind
		}
	}
	return newest
}

// stepRow steps a workflow by its machine, once more if another step moved it first, and then tells its kind's
// OnMoved funcs of each step that moved it. It is the workflow's row, the error of each event the step deleted, and
// the error that stopped it.
func (r *WorkflowRunner) stepRow(ctx context.Context, id string, now int64) (row *workflowdb.Workflow, dropped []error, err error) {
	var moved []WorkflowMoved
	var read *workflowdb.Workflow
	defer func() { r.tellMoved(ctx, read, moved) }() // after the unlock, which is deferred after it
	defer r.lock(id)()
	for range 2 {
		if row, err = r.db.Queries.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: id}); err != nil {
			return nil, dropped, err
		}
		read = row
		k, err := r.kindOf(row)
		if err != nil {
			return row, dropped, err
		}
		kept, more, err := k.kind.Step(ctx, r.db, row, now, r.RecordsKept, r.newest(row.Kind))
		moved = append(moved, kept...)
		if dropped = append(dropped, more...); !errors.Is(err, ErrWorkflowMoved) {
			return row, dropped, err
		}
	}
	return row, dropped, ErrWorkflowMoved
}

// tellMoved tells the OnMoved funcs of a workflow's kind of each step that moved it. One that panics is logged, and
// stops no other func, step or workflow: the step is kept, so it is not told again.
func (r *WorkflowRunner) tellMoved(ctx context.Context, row *workflowdb.Workflow, moved []WorkflowMoved) {
	if len(moved) == 0 {
		return
	}
	k, err := r.kindOf(row)
	if err != nil {
		return
	}
	for _, step := range moved {
		for _, tell := range k.moved {
			func() {
				defer func() {
					if p := recover(); p != nil {
						slog.ErrorContext(ctx, "An OnMoved func of a workflow panicked", "workflow_id", step.ID, "site_id", step.Of.SiteID, "panic", fmt.Sprint(p))
					}
				}()
				tell(ctx, step)
			}()
		}
	}
}

// step steps a workflow as stepRow does, and is the error of each event it deleted with the error that stopped it
func (r *WorkflowRunner) step(ctx context.Context, id string, now int64) error {
	_, dropped, err := r.stepRow(ctx, id, now)
	return errors.Join(append(dropped, err)...)
}

// send sends an effect, if it was not sent since it was read, and keeps how it went: sent, with its sent event, tried
// again after a wait, or failed, with its failed event, at its last try or when its sender says no try can pass. It is
// whether it gave its workflow an event, and an EffectError if it was not sent, or what the DB refused.
func (r *WorkflowRunner) send(ctx context.Context, read *workflowdb.WorkflowEffect, now int64, run *sendRun) (bool, error) {
	try, err := r.tryOf(ctx, read, r.at(now))
	if try == nil {
		return false, err
	}
	// An effect whose kind, or whose name, is not added, as after a rollback, is a try that failed: it waits, so it
	// is not read at each run, and is sent when its kind is added. It is logged for the first of a run only.
	if try.def == nil {
		quiet := !run.firstOf(kindKey(try.row.Kind, try.row.Version) + " " + try.to.Name)
		return r.keepNotSent(ctx, try, try.noSender, r.at(now), quiet)
	}
	if try.kind.limit != nil {
		select {
		case try.kind.limit <- struct{}{}:
			defer func() { <-try.kind.limit }()
		default:
			return false, nil // the kind's sends at one time are at their limit
		}
	}
	defer r.afterKept(try.to.WorkflowID, try.to.Key)()
	result, err := try.kind.call(ctx, try.to)
	if err != nil {
		return r.keepNotSent(ctx, try, err, r.at(now), false)
	}
	return r.keepSent(ctx, try, result, r.at(now))
}

// effectTry is one try to send an effect: its workflow's row, what its sender is given, and its kind and definition.
// With no sender, as its kind or its name is not added, it has no definition, and noSender is why.
type effectTry struct {
	row      *workflowdb.Workflow
	to       WorkflowEffect
	kind     *runnerKind
	def      *workflow.EffectDef
	noSender error
	log      *slog.Logger
}

// tryOf is the next try of an effect as it is now, or none if it is not to send at a time: it was sent, is not due,
// expired, or was deleted with its workflow since it was read
func (r *WorkflowRunner) tryOf(ctx context.Context, read *workflowdb.WorkflowEffect, at int64) (*effectTry, error) {
	effect, err := r.db.Queries.GetWorkflowEffect(ctx, workflowdb.GetWorkflowEffectParams{WorkflowID: read.WorkflowID, EffectKey: read.EffectKey})
	if err != nil || effect.SentAt != nil || effect.NextAttemptAt > at || (effect.ExpiresAt != nil && *effect.ExpiresAt <= at) {
		return nil, notDeleted(err)
	}
	row, err := r.db.Queries.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: effect.WorkflowID})
	if err != nil {
		return nil, notDeleted(err)
	}
	try := &effectTry{row: row, to: WorkflowEffect{WorkflowID: row.ID, Of: WorkflowOf{SiteID: row.SiteID, IdentityID: row.IdentityID, Subject: row.Subject},
		Name: effect.Name, Key: effect.EffectKey, Try: int(effect.Attempts) + 1}}
	if effect.PayloadJson != nil {
		try.to.Payload = json.RawMessage(*effect.PayloadJson)
	}
	try.log = slog.With("workflow_id", row.ID, "site_id", row.SiteID, "effect", effect.Name, "effect_key", effect.EffectKey, "try", try.to.Try)
	if try.kind, try.noSender = r.kindOf(row); try.noSender != nil {
		return try, nil
	}
	if try.def = try.kind.kind.Definition().Effects[effect.Name]; try.def == nil {
		try.noSender = fmt.Errorf("workflow %s: %s is not one of its effects", row.Kind, effect.Name)
	}
	return try, nil
}

// keepSent keeps an effect as sent, with what its sender gave, and gives its workflow the effect's sent event. A send
// that was done is kept though the run was stopped, so it is not sent again.
func (r *WorkflowRunner) keepSent(ctx context.Context, try *effectTry, result any, at int64) (bool, error) {
	sent, err := json.Marshal(result)
	if err != nil {
		try.log.ErrorContext(ctx, "What a workflow's effect sent is not JSON, so it is kept as sent with none", "error", err)
		sent = nil
	}
	return r.keep(context.WithoutCancel(ctx), try.row, try.def.Sent, sent, at, func(ctx context.Context, q *workflowdb.Queries) error {
		return q.SentWorkflowEffect(ctx, workflowdb.SentWorkflowEffectParams{WorkflowID: try.to.WorkflowID, EffectKey: try.to.Key,
			SentAt: at, ResultJson: resultOrNil(sent)})
	})
}

// keepNotSent keeps a try that did not send its effect (cause): the effect is tried again after a wait, or is given
// up, at its last try or when its sender says no try can pass, and then its workflow is given its failed event. A try
// that the run stopped is not kept, so the next run makes it again. An effect with no sender waits for one at each
// try: it has no event that tells its workflow that it failed. It is whether it gave the event, and the EffectError.
func (r *WorkflowRunner) keepNotSent(ctx context.Context, try *effectTry, cause error, at int64, quiet bool) (bool, error) {
	fail, ok := errors.AsType[*EffectError](cause)
	if !ok {
		fail = &EffectError{}
	}
	fail = &EffectError{Permanent: fail.Permanent, After: fail.After,
		Err: fmt.Errorf("workflow %s: effect %s %s, try %d: %w", try.row.ID, try.to.Name, try.to.Key, try.to.Try, cause)}
	if ctx.Err() != nil {
		return false, fail
	}
	why := cause.Error()
	failed, _ := json.Marshal(map[string]string{"error": why[:min(len(why), maxEffectError)]})
	keys := workflowdb.GetWorkflowEffectParams{WorkflowID: try.to.WorkflowID, EffectKey: try.to.Key}
	if try.def == nil || (!fail.Permanent && try.to.Try < try.def.TriesOf()) {
		wait := max(EffectWaits[min(try.to.Try, len(EffectWaits))-1], min(fail.After, EffectWaits[len(EffectWaits)-1]))
		if try.def == nil && !quiet {
			try.log.ErrorContext(ctx, "An effect of a workflow has no sender, and waits for one", "wait", wait, "error", cause)
		} else if try.def != nil {
			try.log.WarnContext(ctx, "An effect of a workflow was not sent, and is tried again", "wait", wait, "error", cause)
		}
		r.keeping.Lock()
		err := r.db.Queries.RetryWorkflowEffect(ctx, workflowdb.RetryWorkflowEffectParams{WorkflowID: keys.WorkflowID,
			EffectKey: keys.EffectKey, NextAttemptAt: at + wait.Milliseconds(), ResultJson: new(string(failed))})
		r.keeping.Unlock()
		if err != nil {
			return false, fmt.Errorf("%v: %w", fail, err)
		}
		return false, fail
	}
	try.log.ErrorContext(ctx, "An effect of a workflow failed, and is not tried again", "permanent", fail.Permanent, "error", cause)
	gave, err := r.keep(ctx, try.row, try.def.Failed, failed, at, func(ctx context.Context, q *workflowdb.Queries) error {
		return q.GiveUpWorkflowEffect(ctx, workflowdb.GiveUpWorkflowEffectParams{WorkflowID: keys.WorkflowID, EffectKey: keys.EffectKey,
			At: at, ResultJson: new(string(failed))})
	})
	if err != nil {
		return false, fmt.Errorf("%v: %w", fail, err)
	}
	return gave, fail
}

// notDeleted is an error of a read, but that of no row: a workflow deleted since it was read, as its site or its
// identity was, with its effects, has nothing to send or to keep, and is not an error of the run
func notDeleted(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

// call calls the sender of an effect, with the time its kind gives a send, and makes a panic of it an error
func (k *runnerKind) call(ctx context.Context, to WorkflowEffect) (result any, err error) {
	timed, cancel := context.WithTimeout(ctx, cmp.Or(k.timeout, EffectTimeout))
	defer cancel()
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("the sender of the effect panicked: %v", p)
		}
	}()
	return k.send[to.Name](timed, to)
}

// keep keeps how an effect went (mark) and gives its workflow the event of that, and is whether it gave the event.
// How the effect went is kept though the event cannot be given, or an effect that was sent is sent again at each run:
// a payload larger than an event holds is given as {"truncated": true, "size": its size}, so a workflow that waits for
// the event moves, and an event that is still refused, as the 101st not yet read, is logged. An ended workflow gets
// none, nor does one deleted while its effect was sent.
func (r *WorkflowRunner) keep(ctx context.Context, row *workflowdb.Workflow, event string, payload json.RawMessage, at int64, mark func(ctx context.Context, q *workflowdb.Queries) error) (bool, error) {
	log := slog.With("workflow_id", row.ID, "site_id", row.SiteID, "event", event)
	if event != "" && len(payload) > maxColumn("workflow_events", "PayloadJson") {
		log.WarnContext(ctx, "What a workflow's effect gave is too large for its event, so the event says only that", "size", len(payload))
		payload, _ = json.Marshal(map[string]any{"truncated": true, "size": len(payload)})
	}
	gave := false
	r.keeping.Lock()
	defer r.keeping.Unlock()
	err := writeWorkflows(ctx, r.db, func(q *workflowdb.Queries) error {
		if err := mark(ctx, q); err != nil {
			return err
		}
		err := addEvent(ctx, q, row.ID, event, payload, at)
		if err != nil && !errors.Is(err, ErrWorkflowEnded) && notDeleted(err) != nil {
			log.ErrorContext(ctx, "A workflow's effect is kept, but the workflow was not given its event", "error", err)
		}
		gave = event != "" && err == nil
		return nil
	})
	return gave && err == nil, err
}

// resultOrNil is what a sender sent as its column keeps it: none for null, or for more than the column holds, as the
// sent event carries all of it
func resultOrNil(b json.RawMessage) *string {
	if len(b) > maxColumn("workflow_effects", "ResultJson") {
		return nil
	}
	return jsonOrNil(b)
}
