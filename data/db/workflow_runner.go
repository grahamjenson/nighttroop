package db

import (
	"context"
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

// WorkflowKind is a workflow's machine as the runner steps it, whatever its context
type WorkflowKind interface {
	Definition() *workflow.Definition
	Step(ctx context.Context, db *workflowdb.DB, id string, now int64) (int, error)
}

type workflowKind[C any] struct{ m *workflow.Machine[C] }

func (k workflowKind[C]) Definition() *workflow.Definition { return k.m.Definition }

func (k workflowKind[C]) Step(ctx context.Context, db *workflowdb.DB, id string, now int64) (int, error) {
	return StepWorkflow(ctx, db, k.m, id, now)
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

// MaxWorkflowRun is how many workflows, and how many effects, a run steps and sends at most each round, and
// runRounds how many rounds a run makes, so an effect's event is stepped, and that step's effects sent, in one run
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
	var errs []error
	for range runRounds {
		ids, err := r.db.Queries.DueWorkflows(ctx, workflowdb.DueWorkflowsParams{Now: now, Limit: MaxWorkflowRun})
		if err != nil {
			return err
		}
		for _, id := range ids {
			errs = append(errs, r.logged(ctx, id, r.step(ctx, id, now)))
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
		return k, fmt.Errorf("workflow %s is %s version %d, which is not added to the runner", row.ID, row.Kind, row.Version)
	}
	return k, nil
}

// step steps a workflow by its machine, once more if another step moved it first
func (r *WorkflowRunner) step(ctx context.Context, id string, now int64) error {
	defer r.lock(id)()
	row, err := r.db.Queries.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: id})
	if err != nil {
		return err
	}
	k, err := r.kindOf(row)
	if err != nil {
		return err
	}
	_, err = k.kind.Step(ctx, r.db, id, now)
	if errors.Is(err, ErrWorkflowMoved) {
		_, err = k.kind.Step(ctx, r.db, id, now)
	}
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
