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

	"github.com/grahamjenson/nighttroop/modules/workflow"
	"nighttroop.t1d.nz/data/sql/workflowdb"
)

// How the runner sends the effects of the workflows (workflow_runner.go): each try, how it went, and the effects that
// expire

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

// EffectWaits are the waits after each failed try of an effect, the last for each try after
var EffectWaits = []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute, 30 * time.Minute, time.Hour}

// maxColumn is the most characters a column of the workflow DB holds, as its schema says (z_limits.go)
func maxColumn(table, field string) int {
	limit, _ := workflowdb.ColumnLimitOf(table, field)
	return limit.MaxLength
}

func keptKey(workflowID, effectKey string) string { return workflowID + "/" + effectKey }

// afterKept waits until the runner has kept how the send of an effect went, if a send of it is not yet kept, and is
// the unlock: until it is called, the effect is not sent again. Work that a sender starts and does not wait for calls
// it before it writes the effect's result, as an alarm's push does, so the runner's write, which is of what the sender
// returned, does not take the place of that result. A sender must not call it before it returns.
func (r *WorkflowRunner) afterKept(workflowID, effectKey string) func() {
	return r.kept.lock(keptKey(workflowID, effectKey))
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
// last try gave the event, in a server before a last try parked the effect. Nor does an effect of a kind that is not
// added to the runner, as the failed event of its YAML is not known: it is parked, so it is a failed effect of /ready
// and is not read again at each run.
func (r *WorkflowRunner) expire(ctx context.Context, effect *workflowdb.WorkflowEffect, now int64) (*workflowdb.Workflow, bool, error) {
	defer r.lock(effect.WorkflowID)()
	row, err := r.db.Queries.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: effect.WorkflowID})
	if err != nil {
		return nil, false, notDeleted(err)
	}
	event := ""
	if k, err := r.kindOf(row); err != nil {
		slog.ErrorContext(ctx, "An effect that expired is parked with no event, as its workflow's kind is not added", "workflow_id", row.ID, "kind", row.Kind, "version", row.Version, "effect", effect.Name)
	} else if def := k.kind.Definition().Effects[effect.Name]; def != nil && int(effect.Attempts) < def.TriesOf() {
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
