package siteapiutils

import (
	"context"
	"database/sql"

	"nighttroop.t1d.nz/data/events"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/livedb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/httputils"
)

// CollectionTx gives a store one transaction per database it writes to, started on first use.
// A transaction, unless it is read only, holds its DB's write lock from its start, and an in memory DB has a single connection, so while one is
// open every other write on that DB waits for it: do network calls and plain Queries reads before the first Control()
// or Site().
// The two transactions commit separately, so they are atomic per DB, not across both.
// See docs/collections.md#one-write
type CollectionTx struct {
	ctx         context.Context
	siteContext *httputils.SiteContext
	controlTx   *sql.Tx
	siteTx      *sql.Tx
	// reportedChanges are the changes to the site's models made in the transaction, published once it commits
	reportedChanges []events.Event
	// before are the rows updated, as they were, whose cold days are marked to be packaged again as it commits, as a
	// row may have moved to another day
	before []any
	// onCommit are called once everything is committed
	onCommit []func()
	// readOnly transactions take no write lock, see NewReadCollectionTx
	readOnly bool
}

func NewCollectionTx(ctx context.Context, siteContext *httputils.SiteContext) *CollectionTx {
	return &CollectionTx{ctx: ctx, siteContext: siteContext}
}

// NewReadCollectionTx is a CollectionTx for a handler that only reads, as a search or a get. Its transactions do not
// take their DB's write lock, so a page being read does not make the site's uploads, or its other pages, wait for it.
// Do not write in one: a write beside it fails that write at once, as the DB is busy.
func NewReadCollectionTx(ctx context.Context, siteContext *httputils.SiteContext) *CollectionTx {
	return &CollectionTx{ctx: ctx, siteContext: siteContext, readOnly: true}
}

func (t *CollectionTx) Control() (*controldb.Queries, error) {
	if t.controlTx == nil {
		tx, err := t.siteContext.ControlDB.SQLiteDB.BeginTx(t.ctx, &sql.TxOptions{ReadOnly: t.readOnly})
		if err != nil {
			return nil, err
		}
		t.controlTx = tx
	}
	return t.siteContext.ControlDB.Queries.WithTx(t.controlTx), nil
}

func (t *CollectionTx) Site() (*sitedb.Queries, error) {
	if t.siteTx == nil {
		tx, err := t.siteContext.SiteDB.SQLiteDB.BeginTx(t.ctx, &sql.TxOptions{ReadOnly: t.readOnly})
		if err != nil {
			return nil, err
		}
		t.siteTx = tx
	}
	return t.siteContext.SiteDB.QueriesWithTx(t.siteTx), nil
}

// Live is the live DB's queries, which are not in the transaction, so a rollback does not undo them
func (t *CollectionTx) Live() *livedb.Queries {
	return t.siteContext.ControlDB.Live.Queries
}

// Finish commits on success, otherwise rolls back
func (t *CollectionTx) Finish(herr *apiutils.HTTPError) *apiutils.HTTPError {
	if herr != nil {
		t.Rollback()
		return herr
	}
	for _, row := range t.before {
		q, err := t.Site()
		if err == nil {
			err = q.MarkStale(t.ctx, row)
		}
		if err != nil {
			t.Rollback()
			return apiutils.ErrInternalServerError
		}
	}
	var err error
	if t.siteTx != nil {
		err = t.siteTx.Commit()
	}
	if t.controlTx != nil {
		if err != nil {
			_ = t.controlTx.Rollback()
		} else {
			err = t.controlTx.Commit()
		}
	}
	if err != nil {
		return apiutils.ErrInternalServerError
	}
	for _, change := range t.reportedChanges {
		t.siteContext.PublishModelChange(change.Action, change.Model)
	}
	for _, committed := range t.onCommit {
		committed()
	}
	return nil
}

// ReportChange reports a change to one of the site's models, its sitedb row, to be published once committed, with an
// update's row before, or nil, whose cold days are marked to be packaged again
func (t *CollectionTx) ReportChange(action events.Action, row, previous any) {
	t.reportedChanges = append(t.reportedChanges, events.Event{Action: action, Model: row})
	if previous != nil {
		t.before = append(t.before, previous)
	}
}

// OnCommit calls committed once everything is committed, and never when it is rolled back, e.g. to record an event a
// background job acts on, so the job sees what was committed
func (t *CollectionTx) OnCommit(committed func()) {
	t.onCommit = append(t.onCommit, committed)
}

// Rollback undoes anything not yet committed. It is safe to defer: after Finish it does nothing.
func (t *CollectionTx) Rollback() {
	for _, tx := range []*sql.Tx{t.siteTx, t.controlTx} {
		if tx != nil {
			_ = tx.Rollback()
		}
	}
}

// SiteQuery runs query, e.g. (*sitedb.Queries).GetInsulinDose, with params in the transaction on the site's DB
func SiteQuery[P, R any](ctx context.Context, collectionTx *CollectionTx, query func(*sitedb.Queries, context.Context, P) (R, error), params P) (R, error) {
	q, err := collectionTx.Site()
	if err != nil {
		var none R
		return none, err
	}
	return query(q, ctx, params)
}

// ControlQuery runs query, e.g. (*controldb.Queries).GetPushCredential, with params in the transaction on the control DB
func ControlQuery[P, R any](ctx context.Context, collectionTx *CollectionTx, query func(*controldb.Queries, context.Context, P) (R, error), params P) (R, error) {
	q, err := collectionTx.Control()
	if err != nil {
		var none R
		return none, err
	}
	return query(q, ctx, params)
}

// SoftDelete soft deletes the site row with id, recording who deleted it.
// softDelete is the row's query, e.g. (*sitedb.Queries).SoftDeleteInsulinDose.
func SoftDelete[P ~struct {
	UpdatedByIdentityName *string
	ID                    string
}](ctx context.Context, collectionTx *CollectionTx, id string, siteContext *httputils.SiteContext, softDelete func(*sitedb.Queries, context.Context, P) (sql.Result, error)) error {
	_, err := SiteQuery(ctx, collectionTx, softDelete, P{UpdatedByIdentityName: &siteContext.IdentityModel.Name, ID: id})
	return err
}

// SearchTotals are what a collection's totals query, e.g. (*sitedb.Queries).GlucoseReadingTotals, counts its search
// matches, without times when it matches none
func SearchTotals[T ~struct {
	Total      int64
	EarliestAt int64
	LatestAt   int64
}](ctx context.Context, collectionTx *CollectionTx, totals func(*sitedb.Queries, context.Context) (*T, error)) (*apiutils.Totals, error) {
	q, err := collectionTx.Site()
	if err != nil {
		return nil, err
	}
	row, err := totals(q, ctx)
	if err != nil {
		return nil, err
	}
	counted := struct {
		Total      int64
		EarliestAt int64
		LatestAt   int64
	}(*row)
	if counted.Total == 0 {
		return &apiutils.Totals{}, nil
	}
	return &apiutils.Totals{Total: counted.Total, EarliestAt: &counted.EarliestAt, LatestAt: &counted.LatestAt}, nil
}
