package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"sync"
	"time"

	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/workflow"
)

// The runner of the workflows (utils/workflow): it steps each workflow that is due, sends each effect that is due by
// the Go function added for it, and gives a workflow the event its YAML names for how an effect went. A workflow is
// stepped by the machine of its kind and version, so a workflow started by an older version ends by it.

// WorkflowKind is a workflow's machine as the runner steps it, whatever its context. Step steps a workflow's row as it
// was just read, and is the error of each event it deleted, and the error that stopped it.
type WorkflowKind interface {
	Definition() *workflow.Definition
	Step(ctx context.Context, db *workflowdb.DB, row *workflowdb.Workflow, now int64) (dropped []error, err error)
}

type workflowKind[C any] struct{ m *workflow.Machine[C] }

func (k workflowKind[C]) Definition() *workflow.Definition { return k.m.Definition }

func (k workflowKind[C]) Step(ctx context.Context, db *workflowdb.DB, row *workflowdb.Workflow, now int64) ([]error, error) {
	_, dropped, err := stepWorkflow(ctx, db, k.m, row, now)
	return dropped, err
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

// SendEffect sends an effect, and is what it sent, which the effect's sent event carries. An error is tried again
// after a wait, until the effect's tries are used.
type SendEffect func(ctx context.Context, effect WorkflowEffect) (any, error)

// WorkflowRunner steps the workflows of the kinds added to it, and sends their effects
type WorkflowRunner struct {
	db    *workflowdb.DB
	kinds map[string]runnerKind
	// locks are held while a workflow is stepped or an effect of it sent, so the cron and a request do not send one
	// effect twice at once. A workflow's lock is one of them, by its ID.
	locks [64]sync.Mutex
}

type runnerKind struct {
	kind WorkflowKind
	send map[string]SendEffect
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
)

// NewWorkflowRunner is a runner of the workflows in db, with no kinds
func NewWorkflowRunner(db *workflowdb.DB) *WorkflowRunner {
	return &WorkflowRunner{db: db, kinds: map[string]runnerKind{}}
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
	r.kinds[key] = runnerKind{kind: kind, send: send}
	return nil
}

func (r *WorkflowRunner) lock(id string) func() {
	h := fnv.New32a()
	_, _ = h.Write([]byte(id))
	l := &r.locks[h.Sum32()%uint32(len(r.locks))]
	l.Lock()
	return l.Unlock
}

// Run steps each workflow that is due, then sends each effect that is due, of every site, in rounds, until no effect
// gave its workflow an event. Each workflow's error is logged, so it stops no other, and is returned with the rest.
func (r *WorkflowRunner) Run(ctx context.Context, now int64) error {
	run := r.expireEffects(ctx, now)
	var errs []error
	for range runRounds {
		failed, err := r.stepDue(ctx, now, run)
		if err != nil {
			return err
		}
		for _, cause := range failed {
			errs = append(errs, cause)
		}
		effects, err := r.db.Queries.DueWorkflowEffects(ctx, workflowdb.DueWorkflowEffectsParams{Now: now, Limit: MaxWorkflowRun})
		if err != nil {
			return err
		}
		gave := false
		for _, effect := range effects {
			event, err := r.send(ctx, effect, now)
			errs = append(errs, r.logged(ctx, effect.WorkflowID, err))
			gave = gave || event
		}
		if !gave {
			break
		}
	}
	return errors.Join(errs...)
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
		return nil, false, err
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
	for range runRounds {
		if err := r.step(ctx, id, now); err != nil {
			return errors.Join(append(failed, err)...)
		}
		effects, err := r.db.Queries.WorkflowDueEffects(ctx, workflowdb.WorkflowDueEffectsParams{WorkflowID: id, Now: now})
		if err != nil {
			return err
		}
		gave := false
		for _, effect := range effects {
			event, err := r.send(ctx, effect, now)
			if err != nil {
				failed = append(failed, err)
			}
			gave = gave || event
		}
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
func (r *WorkflowRunner) kindOf(row *workflowdb.Workflow) (runnerKind, error) {
	k, ok := r.kinds[kindKey(row.Kind, row.Version)]
	if !ok {
		return k, fmt.Errorf("workflow %s is %s version %d, %w", row.ID, row.Kind, row.Version, errKindNotAdded)
	}
	return k, nil
}

var errKindNotAdded = errors.New("which is not added to the runner")

// stepRow steps a workflow by its machine, once more if another step moved it first. It is the workflow's row, the
// error of each event the step deleted, and the error that stopped it.
func (r *WorkflowRunner) stepRow(ctx context.Context, id string, now int64) (row *workflowdb.Workflow, dropped []error, err error) {
	defer r.lock(id)()
	for range 2 {
		if row, err = r.db.Queries.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: id}); err != nil {
			return nil, dropped, err
		}
		k, err := r.kindOf(row)
		if err != nil {
			return row, dropped, err
		}
		more, err := k.kind.Step(ctx, r.db, row, now)
		if dropped = append(dropped, more...); !errors.Is(err, ErrWorkflowMoved) {
			return row, dropped, err
		}
	}
	return row, dropped, ErrWorkflowMoved
}

// step steps a workflow as stepRow does, and is the error of each event it deleted with the error that stopped it
func (r *WorkflowRunner) step(ctx context.Context, id string, now int64) error {
	_, dropped, err := r.stepRow(ctx, id, now)
	err = errors.Join(append(dropped, err)...)
	return err
}

// send sends an effect, if it was not sent since it was read, and keeps how it went: sent, with its sent event, tried
// again after a wait, or, at its last try, failed, with its failed event. It is whether it gave its workflow an event,
// and the sender's error.
func (r *WorkflowRunner) send(ctx context.Context, read *workflowdb.WorkflowEffect, now int64) (bool, error) {
	defer r.lock(read.WorkflowID)()
	effect, err := r.db.Queries.GetWorkflowEffect(ctx, workflowdb.GetWorkflowEffectParams{WorkflowID: read.WorkflowID, EffectKey: read.EffectKey})
	if err != nil || effect.SentAt != nil || effect.NextAttemptAt > now || (effect.ExpiresAt != nil && *effect.ExpiresAt <= now) {
		return false, err
	}
	row, err := r.db.Queries.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: effect.WorkflowID})
	if err != nil {
		return false, err
	}
	k, err := r.kindOf(row)
	if err != nil {
		return false, err
	}
	def := k.kind.Definition().Effects[effect.Name]
	if def == nil {
		return false, fmt.Errorf("workflow %s: %s is not one of its effects", row.Kind, effect.Name)
	}
	to := WorkflowEffect{WorkflowID: row.ID, Of: WorkflowOf{SiteID: row.SiteID, IdentityID: row.IdentityID, Subject: row.Subject},
		Name: effect.Name, Key: effect.EffectKey, Try: int(effect.Attempts) + 1}
	if effect.PayloadJson != nil {
		to.Payload = json.RawMessage(*effect.PayloadJson)
	}
	result, sendErr := k.send[effect.Name](ctx, to)
	keys := workflowdb.GetWorkflowEffectParams{WorkflowID: effect.WorkflowID, EffectKey: effect.EffectKey}
	if sendErr == nil {
		sent, err := json.Marshal(result)
		if err != nil {
			return false, err
		}
		return def.Sent != "", writeWorkflows(ctx, r.db, func(q *workflowdb.Queries) error {
			if err := q.SentWorkflowEffect(ctx, workflowdb.SentWorkflowEffectParams{WorkflowID: keys.WorkflowID, EffectKey: keys.EffectKey,
				SentAt: now, ResultJson: resultOrNil(sent)}); err != nil {
				return err
			}
			return eventUnlessEnded(addEvent(ctx, q, row.ID, def.Sent, sent, now))
		})
	}
	why := sendErr.Error()
	if len(why) > maxEffectError {
		why = why[:maxEffectError]
	}
	failed, _ := json.Marshal(map[string]string{"error": why})
	sendErr = fmt.Errorf("workflow %s: effect %s %s, try %d: %w", row.ID, effect.Name, effect.EffectKey, to.Try, sendErr)
	if to.Try < def.TriesOf() {
		wait := EffectWaits[min(to.Try, len(EffectWaits))-1]
		return false, errors.Join(sendErr, r.db.Queries.RetryWorkflowEffect(ctx, workflowdb.RetryWorkflowEffectParams{WorkflowID: keys.WorkflowID,
			EffectKey: keys.EffectKey, NextAttemptAt: now + wait.Milliseconds(), ResultJson: new(string(failed))}))
	}
	return def.Failed != "", errors.Join(sendErr, writeWorkflows(ctx, r.db, func(q *workflowdb.Queries) error {
		if err := q.GiveUpWorkflowEffect(ctx, workflowdb.GiveUpWorkflowEffectParams{WorkflowID: keys.WorkflowID, EffectKey: keys.EffectKey,
			At: now, ResultJson: new(string(failed))}); err != nil {
			return err
		}
		return eventUnlessEnded(addEvent(ctx, q, row.ID, def.Failed, failed, now))
	}))
}

// eventUnlessEnded is an event's error, but none when the workflow ended, as its effects are still sent, and an effect
// sent must be kept as sent
func eventUnlessEnded(err error) error {
	if errors.Is(err, ErrWorkflowEnded) {
		return nil
	}
	return err
}

// resultOrNil is what a sender sent as its column keeps it: none for null, or for more than the column holds, as the
// sent event carries all of it
func resultOrNil(b json.RawMessage) *string {
	if len(b) > 2048 {
		return nil
	}
	return jsonOrNil(b)
}
