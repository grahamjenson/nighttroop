package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/grahamjenson/nighttroop/modules/workflow"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	nterrors "nighttroop.t1d.nz/utils/errors"
	"nighttroop.t1d.nz/utils/security"
)

// The workflows of each site (modules/workflow) in the workflow DB. A workflow's row is its state and its context, so
// it is all its Go tasks keep. StartWorkflow starts one, AddWorkflowEvent gives one an event, and StepWorkflow steps
// one by its events and its wait. Each step is one transaction: it moves the row only if no other step moved it since
// it was read, and adds the step's record and effects, and deletes the event it read. The step that ends a workflow
// deletes each event it has not read.

// WorkflowOf is what a workflow is of: an identity of a site, or 0 for the site itself, and a subject, as a connector's
// type, for a site or an identity with more than one workflow of a kind
type WorkflowOf struct {
	SiteID     string
	IdentityID int64
	Subject    string
}

var (
	// ErrWorkflowOpen is a start of a workflow of a kind for a thing that has one open already
	ErrWorkflowOpen = errors.New("workflow: one of this kind is already open")
	// ErrWorkflowMoved is a step of a workflow that another step moved since it was read: step it again
	ErrWorkflowMoved = errors.New("workflow: another step moved it first")
	// ErrWorkflowEnded is an event for a workflow that ended
	ErrWorkflowEnded = errors.New("workflow: it ended")
	// ErrTooManyWorkflowEvents is an event for a workflow with MaxWorkflowEvents not yet read
	ErrTooManyWorkflowEvents = errors.New("workflow: too many events not yet read")
	// ErrWorkflowStepRefused is a step that cannot be kept, now or when it is run again, as its context is more than
	// the DB keeps. A step that the DB did not keep this time, as it was busy, is not one.
	ErrWorkflowStepRefused = errors.New("workflow: the step cannot be kept")
)

// MaxWorkflowEvents is how many events a workflow can have not yet read, and how many a step of it reads, and
// maxRefusedReason how many characters of why a step was refused a record keeps
const (
	MaxWorkflowEvents = 100
	maxRefusedReason  = 512
)

// RecordsKept is how many records each workflow of a site keeps, the newest: its control setting max_workflow_records
// in effect (ControlDB.MaxWorkflowRecords). With none, as in a test with no control DB, and for a workflow of the
// server, it is controldb.DefaultMaxWorkflowRecords.
type RecordsKept func(ctx context.Context, siteID string) (int64, error)

// StartWorkflow starts a workflow of a thing with its context, at a time, and is its ID
func StartWorkflow[C any](ctx context.Context, db *workflowdb.DB, m *workflow.Machine[C], of WorkflowOf, c C, at int64) (string, error) {
	var id string
	err := writeWorkflows(ctx, db, func(q *workflowdb.Queries) (err error) {
		id, err = startWorkflow(ctx, q, m, of, c, at)
		return err
	})
	return id, err
}

// WorkflowID is the ID of a new workflow of a kind: the kind, "_" and 8 secure random letters and digits, as
// alarming_Xq3vT9aB, so an ID says what it is, and is not used again when the workflow DB is made again, empty
func WorkflowID(kind string) string {
	return kind + "_" + security.SecureRandomString(8, security.API_KEY_CHAR_SET)
}

// startWorkflow starts a workflow in a transaction, as StartWorkflow does
func startWorkflow[C any](ctx context.Context, q *workflowdb.Queries, m *workflow.Machine[C], of WorkflowOf, c C, at int64) (string, error) {
	s, rec, err := m.Start(c, at)
	if err != nil {
		return "", err
	}
	contextJSON, err := json.Marshal(s.Context)
	if err != nil {
		return "", err
	}
	id := WorkflowID(m.Definition.Name)
	err = q.CreateWorkflow(ctx, workflowdb.CreateWorkflowParams{ID: id, Kind: m.Definition.Name, Version: int64(m.Definition.Version),
		SiteID: of.SiteID, IdentityID: of.IdentityID, Subject: of.Subject, State: s.State, ContextJson: string(contextJSON),
		Seq: s.Seq, EnteredAt: s.EnteredAt, WakeAt: s.WakeAt, StartedAt: at, UpdatedAt: at, EndedAt: endedAt(m, s, at)})
	if nterrors.IsSQLUniqueViolationError(err) {
		return "", ErrWorkflowOpen
	} else if err != nil {
		return "", err
	}
	return id, keepStep(ctx, q, id, s.Seq, rec)
}

// AddWorkflowEvent gives a workflow an event, which its next step reads
func AddWorkflowEvent(ctx context.Context, db *workflowdb.DB, id string, event string, payload json.RawMessage, at int64) error {
	return writeWorkflows(ctx, db, func(q *workflowdb.Queries) error { return addEvent(ctx, q, id, event, payload, at) })
}

// addEvent gives a workflow an event in a transaction, or does nothing for no event
func addEvent(ctx context.Context, q *workflowdb.Queries, id string, event string, payload json.RawMessage, at int64) error {
	if event == "" {
		return nil
	}
	row, err := q.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: id})
	if err != nil {
		return err
	} else if row.EndedAt != nil {
		return ErrWorkflowEnded
	}
	if count, err := q.CountWorkflowEvents(ctx, workflowdb.CountWorkflowEventsParams{WorkflowID: id}); err != nil {
		return err
	} else if count >= MaxWorkflowEvents {
		return ErrTooManyWorkflowEvents
	}
	return q.CreateWorkflowEvent(ctx, workflowdb.CreateWorkflowEventParams{WorkflowID: id, Event: event, PayloadJson: jsonOrNil(payload), OccurredAt: at})
}

// AddWorkflowEventIfOpen gives the open workflow of a kind of a thing an event, and does nothing if the thing has
// none open, as an event that only a running workflow takes
func AddWorkflowEventIfOpen(ctx context.Context, db *workflowdb.DB, kind string, of WorkflowOf, event string, payload json.RawMessage, at int64) error {
	row, err := db.Queries.GetOpenWorkflow(ctx, workflowdb.GetOpenWorkflowParams{Kind: kind, SiteID: of.SiteID, IdentityID: of.IdentityID, Subject: of.Subject})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	return AddWorkflowEvent(ctx, db, row.ID, event, payload, at)
}

// AddWorkflowEventOrStart gives the open workflow of a kind of a thing an event and, if the thing has none open, as
// its last one ended, first starts one with an empty context. The event must be one that starts the workflow
// (triggers: events: in its YAML). An event whose when (triggers: when:) says that its payload starts none is given
// only to a workflow that is open: with none open, it does nothing, and the ID is "". It is one transaction, so a workflow is not started without its event, and of two
// at the same time one starts the workflow and the other adds to it. It is the workflow's ID.
func AddWorkflowEventOrStart[C any](ctx context.Context, db *workflowdb.DB, m *workflow.Machine[C], of WorkflowOf, event string, payload json.RawMessage, at int64) (string, error) {
	if !m.Definition.StartedBy(event) {
		return "", fmt.Errorf("workflow %s: event %s is not one of its triggers, so starts none", m.Definition.Name, event)
	}
	var id string
	var c C
	err := writeWorkflows(ctx, db, func(q *workflowdb.Queries) error {
		row, err := q.GetOpenWorkflow(ctx, workflowdb.GetOpenWorkflowParams{Kind: m.Definition.Name, SiteID: of.SiteID, IdentityID: of.IdentityID, Subject: of.Subject})
		if errors.Is(err, sql.ErrNoRows) && !m.Starts(event, payload) {
			return nil
		} else if errors.Is(err, sql.ErrNoRows) {
			id, err = startWorkflow(ctx, q, m, of, c, at)
		} else if err == nil {
			id = row.ID
		}
		if err != nil {
			return err
		}
		return addEvent(ctx, q, id, event, payload, at)
	})
	if err != nil {
		return "", err
	}
	return id, nil
}

// StepWorkflow steps a workflow by each event it has not read, oldest first, then by now if its wait has ended, and is
// how many steps moved it. An event is read at its time, or at the time the workflow entered its state, if later. An
// event whose step fails, or cannot be kept (ErrWorkflowStepRefused), is deleted, so it does not stop the events after
// it, and its error is returned. A wait that ends in a step that cannot be kept ends the workflow where it is
// (endRefused), and its error is returned. A step that ends the workflow is its last.
func StepWorkflow[C any](ctx context.Context, db *workflowdb.DB, m *workflow.Machine[C], id string, now int64) (int, error) {
	row, err := db.Queries.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: id})
	if err != nil {
		return 0, err
	}
	kept, dropped, err := stepWorkflow(ctx, db, m, row, now, nil, KindOf(m))
	return len(kept), errors.Join(append(dropped, err)...)
}

// stepWorkflow is StepWorkflow of a workflow's row as it was just read: it is the record of each step that moved it and
// was kept, even when an error stopped it after, and the error of each event it deleted apart from the error that
// stopped it. After each step that moved it, it deletes the oldest records it has more of than kept says its site
// keeps (trimRecords). A step that ends it in a state that continues starts a workflow of successor (continueWorkflow).
func stepWorkflow[C any](ctx context.Context, db *workflowdb.DB, m *workflow.Machine[C], row *workflowdb.Workflow, now int64, kept RecordsKept, successor WorkflowKind) (moved []WorkflowMoved, dropped []error, err error) {
	id, of := row.ID, WorkflowOf{SiteID: row.SiteID, IdentityID: row.IdentityID, Subject: row.Subject}
	if row.EndedAt != nil {
		return nil, nil, nil
	}
	if row.Kind != m.Definition.Name || row.Version != int64(m.Definition.Version) {
		return nil, nil, fmt.Errorf("workflow %s is %s version %d, not %s version %d", id, row.Kind, row.Version, m.Definition.Name, m.Definition.Version)
	} else if m.Definition.States[row.State] == nil {
		return nil, nil, fmt.Errorf("workflow %s is in state %s, which %s version %d does not have", id, row.State, row.Kind, row.Version)
	}
	s := workflow.Snapshot[C]{State: row.State, Seq: row.Seq, EnteredAt: row.EnteredAt, WakeAt: row.WakeAt}
	if err := json.Unmarshal([]byte(row.ContextJson), &s.Context); err != nil {
		return nil, nil, err
	}
	events, err := db.Queries.WorkflowEvents(ctx, workflowdb.WorkflowEventsParams{WorkflowID: id, Limit: MaxWorkflowEvents})
	if err != nil {
		return nil, nil, err
	}
	step := func(in workflow.Input, event *workflowdb.WorkflowEvent) error {
		next, rec, err := m.Step(s, in)
		failed := err != nil
		if !failed {
			err = commitStep(ctx, db, m, id, s, next, rec, event, continuing{successor, of})
		}
		cannotBeKept := errors.Is(err, ErrWorkflowStepRefused)
		switch {
		case event != nil && (failed || cannotBeKept):
			// The same event gives the same step each time, so it is deleted, and does not stop the events after it
			dropped = append(dropped, fmt.Errorf("workflow %s: event %s: %w", id, event.Event, err))
			return writeWorkflows(ctx, db, func(q *workflowdb.Queries) error {
				return q.DeleteWorkflowEvent(ctx, workflowdb.DeleteWorkflowEventParams{ID: event.ID})
			})
		case cannotBeKept:
			return endRefused(ctx, db, m, id, s, in.At, err) // a wait that ended has no event to delete
		case err != nil:
			return err
		}
		if len(rec.Moves) > 0 {
			contextJSON, _ := json.Marshal(next.Context) // commitStep kept it, so it is JSON
			moved = append(moved, WorkflowMoved{ID: id, Of: of, Record: rec, Context: contextJSON})
			trimRecords(ctx, db, row, next.Seq, kept)
		}
		s = next
		return nil
	}
	for _, event := range events {
		in := workflow.Input{At: max(event.OccurredAt, s.EnteredAt), Event: event.Event}
		if event.PayloadJson != nil {
			in.Payload = json.RawMessage(*event.PayloadJson)
		}
		if err := step(in, event); err != nil || endedAt(m, s, in.At) != nil {
			return moved, dropped, err
		}
	}
	if s.WakeAt != nil && now >= *s.WakeAt {
		return moved, dropped, step(workflow.Input{At: now}, nil)
	}
	return moved, dropped, nil
}

// endRefused ends a workflow whose wait ended in a step that cannot be kept (cause), and is that error. Such a step
// has no event to delete, and is refused each time it is run again, so the workflow would be due at each run for ever.
// It ends in the state and with the context it has, with a record that says why, and its events not read are deleted,
// in one transaction, only if no other step moved it. So the thing's next event starts a new workflow.
func endRefused[C any](ctx context.Context, db *workflowdb.DB, m *workflow.Machine[C], id string, s workflow.Snapshot[C], at int64, cause error) error {
	contextJSON, err := json.Marshal(s.Context)
	if err != nil {
		return err
	}
	why := cause.Error()
	rec := workflow.Record{Version: m.Definition.Version, Input: workflow.Input{At: at}, From: s.State, To: s.State, Refused: why[:min(len(why), maxRefusedReason)]}
	err = writeWorkflows(ctx, db, func(q *workflowdb.Queries) error {
		n, err := q.StepWorkflow(ctx, workflowdb.StepWorkflowParams{ID: id, Was: s.Seq, State: s.State, ContextJson: string(contextJSON),
			Seq: s.Seq + 1, EnteredAt: s.EnteredAt, WakeAt: s.WakeAt, UpdatedAt: at, EndedAt: &at})
		if err != nil {
			return err
		} else if n == 0 {
			return ErrWorkflowMoved
		}
		if err := keepStep(ctx, q, id, s.Seq+1, rec); err != nil {
			return err
		}
		return q.DeleteWorkflowEvents(ctx, workflowdb.DeleteWorkflowEventsParams{WorkflowID: id})
	})
	if err != nil {
		return err
	}
	return fmt.Errorf("workflow %s: its wait ended in a step that cannot be kept, so the workflow is ended: %w", id, cause)
}

// continuing is the kind and the thing of the workflow that goes on from one that ends in a state that continues
type continuing struct {
	successor WorkflowKind
	of        WorkflowOf
}

// commitStep keeps a step: the workflow's row, only if its seq is still the one it was stepped from, the step's record
// and effects if it moved, and the deletion of the event it read, or of each event it has if the step ended it, or the
// workflow that goes on from it if it ended in a state that continues (continueWorkflow). A step
// that did not move is kept too, so the event it read is deleted only if no other step moved the workflow since, as the
// event could move it from where that left it. A step with a row the DB's limits refuse is ErrWorkflowStepRefused.
func commitStep[C any](ctx context.Context, db *workflowdb.DB, m *workflow.Machine[C], id string, was, next workflow.Snapshot[C], rec workflow.Record, event *workflowdb.WorkflowEvent, goOn continuing) error {
	contextJSON, err := json.Marshal(next.Context)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrWorkflowStepRefused, err)
	}
	ended := endedAt(m, next, rec.Input.At)
	err = writeWorkflows(ctx, db, func(q *workflowdb.Queries) error {
		n, err := q.StepWorkflow(ctx, workflowdb.StepWorkflowParams{ID: id, Was: was.Seq, State: next.State, ContextJson: string(contextJSON),
			Seq: next.Seq, EnteredAt: next.EnteredAt, WakeAt: next.WakeAt, UpdatedAt: rec.Input.At, EndedAt: ended})
		if err != nil {
			return err
		} else if n == 0 {
			return ErrWorkflowMoved
		}
		if len(rec.Moves) > 0 {
			if err := keepStep(ctx, q, id, next.Seq, rec); err != nil {
				return err
			}
		}
		if ended != nil && m.Definition.States[next.State].Continue {
			// An event the step did not read goes on to the workflow after it, with those not read yet
			if event != nil && m.Definition.Read(rec) {
				if err := q.DeleteWorkflowEvent(ctx, workflowdb.DeleteWorkflowEventParams{ID: event.ID}); err != nil {
					return err
				}
			}
			return continueWorkflow(ctx, q, goOn, id, next.State, m.Definition.States[next.State].Forget, contextJSON, rec.Input.At)
		} else if ended != nil {
			return q.DeleteWorkflowEvents(ctx, workflowdb.DeleteWorkflowEventsParams{WorkflowID: id})
		} else if event != nil {
			return q.DeleteWorkflowEvent(ctx, workflowdb.DeleteWorkflowEventParams{ID: event.ID})
		}
		return nil
	})
	if nterrors.IsSQLConstraint(err) {
		return fmt.Errorf("%w: %w", ErrWorkflowStepRefused, err)
	}
	return err
}

// continueWorkflow starts the workflow that goes on from one that ended in a state that continues, in its transaction:
// one of the same thing, by the newest version of its kind, with its context. It gets the events the one that ended
// did not read. With forget, the workflows of the thing that continued before are deleted, with their records, so the
// thing keeps the records of the one that ended and the one that goes on, as a workflow that did not end keeps its
// newest records. Without it, they are trimmed as other ended workflows are.
func continueWorkflow(ctx context.Context, q *workflowdb.Queries, goOn continuing, id, state string, forget bool, contextJSON []byte, at int64) error {
	next, err := goOn.successor.start(ctx, q, goOn.of, contextJSON, at)
	if err != nil {
		return err
	}
	if err := q.MoveWorkflowEvents(ctx, workflowdb.MoveWorkflowEventsParams{From: id, To: next}); err != nil {
		return err
	}
	if !forget {
		return nil
	}
	return q.DeleteContinuedWorkflows(ctx, workflowdb.DeleteContinuedWorkflowsParams{SiteID: goOn.of.SiteID, Kind: goOn.successor.Definition().Name,
		IdentityID: goOn.of.IdentityID, Subject: goOn.of.Subject, State: state, Keep: id})
}

// keepStep adds a step's record, and each effect it sent, to send now
func keepStep(ctx context.Context, q *workflowdb.Queries, id string, seq int64, rec workflow.Record) error {
	recordJSON, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrWorkflowStepRefused, err)
	}
	if err := q.CreateWorkflowRecord(ctx, workflowdb.CreateWorkflowRecordParams{WorkflowID: id, Seq: seq, FromState: rec.From,
		ToState: rec.To, RecordJson: string(recordJSON), OccurredAt: rec.Input.At}); err != nil {
		return err
	}
	for _, effect := range rec.Effects {
		if err := q.CreateWorkflowEffect(ctx, workflowdb.CreateWorkflowEffectParams{WorkflowID: id, EffectKey: effect.Key, Name: effect.Name,
			PayloadJson: jsonOrNil(effect.Payload), OccurredAt: rec.Input.At, ExpiresAt: effect.ExpiresAt}); err != nil {
			return err
		}
	}
	return nil
}

// deleteOldRecords deletes at most 100 of a workflow's oldest records, up to a step. A test makes it fail.
var deleteOldRecords = (*workflowdb.Queries).DeleteWorkflowRecordsUpTo

// trimRecords deletes the records of a workflow that are older than the newest its site keeps, at most 100 of them,
// after the step seq that added a record is kept. It is a write of its own, and returns no error, so it cannot stop
// or undo the step: a delete that fails, as of a full disk, can undo the whole of the transaction it is in. If the
// delete fails, or how many the site keeps cannot be read, it logs that and deletes nothing. The next step that moves
// the workflow then deletes them. No site keeps fewer than controldb.MinMaxWorkflowRecords, so up to that step it
// reads nothing.
func trimRecords(ctx context.Context, db *workflowdb.DB, row *workflowdb.Workflow, seq int64, kept RecordsKept) {
	if seq <= controldb.MinMaxWorkflowRecords {
		return
	}
	most, err := controldb.DefaultMaxWorkflowRecords, error(nil)
	if kept != nil && row.SiteID != "" {
		most, err = kept(ctx, row.SiteID)
	}
	if err == nil && seq > most {
		err = writeWorkflows(ctx, db, func(q *workflowdb.Queries) error {
			_, err := deleteOldRecords(q, ctx, workflowdb.DeleteWorkflowRecordsUpToParams{WorkflowID: row.ID, Seq: seq - most})
			return err
		})
	}
	if err != nil {
		slog.WarnContext(ctx, "Cannot delete the old records of a workflow, so it keeps them until its next step", "workflow_id", row.ID, "site_id", row.SiteID, "error", err)
	}
}

// endedAt is the time a workflow ended, if it is in an end state. A state the definition does not have is not one.
func endedAt[C any](m *workflow.Machine[C], s workflow.Snapshot[C], at int64) *int64 {
	if state := m.Definition.States[s.State]; state != nil && state.End {
		return &at
	}
	return nil
}

// jsonOrNil is JSON as a column keeps it: none for no JSON or null
func jsonOrNil(b json.RawMessage) *string {
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	s := string(b)
	return &s
}

// workflowWrites is held for each write transaction of the workflow DB, so the writes of this server take turns in
// the order they came. Without it they each wait on the DB's write lock, which is not given in order: with many
// writers at once, one waited more than the 5 seconds the DB allows and failed as busy.
var workflowWrites sync.Mutex

// writeWorkflows runs write in one write transaction of the workflow DB, and commits it if write returns no error
func writeWorkflows(ctx context.Context, db *workflowdb.DB, write func(q *workflowdb.Queries) error) error {
	workflowWrites.Lock()
	defer workflowWrites.Unlock()
	tx, err := db.SQLiteDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := write(db.Queries.WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit()
}
