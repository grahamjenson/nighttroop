package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/grahamjenson/nighttroop/modules/workflow"
	"nighttroop.t1d.nz/data/sql/workflowdb"
)

// The runner of the workflows (modules/workflow): it steps each workflow that is due, sends each effect that is due by
// the Go function added for it, and gives a workflow the event its YAML names for how an effect went. A workflow is
// stepped by the machine of its kind and version, so a workflow started by an older version ends by it.
//
// The steps are in workflow_runner_step.go, the sends in workflow_runner_send.go, and the locks in workflow_keylocks.go.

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
	// scheduling is held while the workflows that a schedule triggers are started (startScheduled)
	scheduling sync.Mutex
	// waits are the workflows whose step at the end of a wait failed, which are tried less often (workflow_runner_step.go)
	waits failedWaits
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
	// nextStart is when the kind's schedule trigger starts its next workflow, 0 before the first run (startScheduled)
	nextStart int64
}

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

// Run steps each workflow that is due, then sends each effect that is due, of every site, in rounds, until no effect
// gave its workflow an event. Each workflow's error is logged, so it stops no other, and is returned with the rest.
// An effect that was not sent is logged and tried again, and is not the run's error: only what the DB refused is.
func (r *WorkflowRunner) Run(ctx context.Context, now int64) error {
	run := r.expireEffects(ctx, now)
	errs := r.startScheduled(ctx, now)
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

// startScheduled starts a workflow of each kind that a schedule triggers (triggers: schedule: in its YAML) and whose
// time has come, by the newest version added, as a workflow of the server, with an empty context. The first run of a
// server starts none, and takes each schedule's next time, so a time that passed while the server was stopped is not
// run. A kind whose last workflow is still open starts no other, and waits for its next time, as a cron job that is
// still running is not run again. It is what the DB refused.
func (r *WorkflowRunner) startScheduled(ctx context.Context, now int64) (errs []error) {
	r.scheduling.Lock()
	defer r.scheduling.Unlock()
	for _, k := range r.kinds {
		d := k.kind.Definition()
		if d.Triggers == nil || d.Triggers.Schedule == nil || r.newest(d.Name).Definition().Version != d.Version {
			continue
		}
		due := k.nextStart != 0 && now >= k.nextStart
		if k.nextStart == 0 || due {
			k.nextStart = d.Triggers.Schedule.Next(now)
		}
		if !due {
			continue
		}
		err := writeWorkflows(ctx, r.db, func(q *workflowdb.Queries) error {
			_, err := k.kind.start(ctx, q, WorkflowOf{}, []byte("{}"), now)
			return err
		})
		if errors.Is(err, ErrWorkflowOpen) {
			slog.InfoContext(ctx, "Workflow not started by its schedule, as the last one is still open", "kind", d.Name)
		} else if err != nil {
			errs = append(errs, fmt.Errorf("workflow %s was not started by its schedule: %w", d.Name, err))
		}
	}
	return errs
}

// Definition is the definition of a version of a kind, or nil if it is not added, as a version that a deploy removed
func (r *WorkflowRunner) Definition(kind string, version int64) *workflow.Definition {
	if k := r.kinds[kindKey(kind, version)]; k != nil {
		return k.kind.Definition()
	}
	return nil
}

// Definitions are the definitions of the kinds added, each version of each
func (r *WorkflowRunner) Definitions() (definitions []*workflow.Definition) {
	for _, k := range r.kinds {
		definitions = append(definitions, k.kind.Definition())
	}
	return definitions
}

// Kept are the names of the kinds added, in order, by how long a workflow of the kind is kept after it ends: the
// keep of the newest version of its YAML. A kind whose YAML does not say is not in it.
func (r *WorkflowRunner) Kept() map[time.Duration][]string {
	kept := map[time.Duration][]string{}
	for _, k := range r.kinds {
		name := k.kind.Definition().Name
		if keep := r.newest(name).Definition().KeepFor(); keep > 0 && !slices.Contains(kept[keep], name) {
			kept[keep] = append(kept[keep], name)
			slices.Sort(kept[keep])
		}
	}
	return kept
}

// ScheduleNow makes each schedule due, so the next run starts a workflow of each kind that a schedule triggers. Tests
// call it to run the jobs at once, with no wait for their times.
func (r *WorkflowRunner) ScheduleNow() {
	r.scheduling.Lock()
	defer r.scheduling.Unlock()
	for _, k := range r.kinds {
		k.nextStart = 1
	}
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
