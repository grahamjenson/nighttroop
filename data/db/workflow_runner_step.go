package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"nighttroop.t1d.nz/data/sql/workflowdb"
)

// How the runner steps the workflows that are due (workflow_runner.go), and what a run logs of them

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
			if !tried[row.ID] && !run.failed[row.ID] && r.waits.due(row.ID, now) {
				try(row.ID)
				r.waits.tried(row.ID, now, run.failed[row.ID])
			}
			wake, id = *row.WakeAt, row.ID
		}
		if len(due) < MaxWorkflowRun {
			return run.log(ctx), nil
		}
	}
}

// failedWaits are the workflows whose step at the end of a wait failed, as its task returned an error, with how many
// times in a row and when each is tried next. Such a step has no event to delete, so it would fail, and log an error,
// at each run until a deploy corrects its task. It is tried after MinWaitRetry, then after 2 times that, to
// MaxWaitRetry. They are in memory: a server that starts tries each one again at once.
type failedWaits struct {
	lock  sync.Mutex
	fails map[string]int
	next  map[string]int64
}

const (
	MinWaitRetry = 10 * time.Second
	// MaxWaitRetry is less than WorkflowLate, so a workflow that stays due is tried in the time it becomes late by
	MaxWaitRetry = 4 * time.Minute
)

// due is whether a workflow's step at the end of its wait is tried now: it did not fail before, or its time has come
func (w *failedWaits) due(id string, now int64) bool {
	w.lock.Lock()
	defer w.lock.Unlock()
	return now >= w.next[id]
}

// tried keeps how a workflow's step at the end of its wait went: one that failed is tried later, each time 2 times
// later than before, and one that passed is forgotten
func (w *failedWaits) tried(id string, now int64, failed bool) {
	w.lock.Lock()
	defer w.lock.Unlock()
	if !failed {
		delete(w.fails, id)
		delete(w.next, id)
		return
	}
	if w.fails == nil {
		w.fails, w.next = map[string]int{}, map[string]int64{}
	}
	if len(w.next) >= MaxWorkflowRun { // forget the ones not due for a long time, as a workflow deleted with its site
		for was, next := range w.next {
			if now-next > MaxWaitRetry.Milliseconds() {
				delete(w.fails, was)
				delete(w.next, was)
			}
		}
	}
	wait := min(MinWaitRetry<<min(w.fails[id], 10), MaxWaitRetry)
	w.fails[id]++
	w.next[id] = now + wait.Milliseconds()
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
