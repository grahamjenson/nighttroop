package nscollections

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"

	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/models/nightscoutmodels"
	"nighttroop.t1d.nz/server/nightscoutapi/nsquery"
	"nighttroop.t1d.nz/server/nightscoutapi/nsutils"
	"nighttroop.t1d.nz/utils/apiutils/apiquery"
	"nighttroop.t1d.nz/utils/consts"
)

type EntriesCollection struct {
	named[nightscoutmodels.Entry, sitedb.GlucoseReading]
}

func NewEntriesCollection() CollectionStore {
	return NewCollection[nightscoutmodels.Entry, sitedb.GlucoseReading](EntriesCollection{
		named[nightscoutmodels.Entry, sitedb.GlucoseReading]{nsutils.Entries, nightscoutmodels.DBModelToEntry},
	})
}

// Cannot change properties

func (c EntriesCollection) Validate(nsModel nightscoutmodels.Entry, dbModel *sitedb.GlucoseReading) *nsutils.HTTPError {
	if err := validateEntryDate(nsModel); err != nil {
		return err
	}
	if err := validateEntryNotErrorCode(nsModel); err != nil {
		return err
	}
	return validateEntryType(nsModel, dbModel)
}

// validateEntryNotErrorCode refuses a CGM's error code, a sgv of 1 to 12 (Dexcom's special values), as glucose out of
// range, so a batch leaves it out: Nightscout shows one as ?, but a follower reading it as glucose, as Trio's
// Nightscout CGM does, takes it for a severe low
func validateEntryNotErrorCode(nsModel nightscoutmodels.Entry) *nsutils.HTTPError {
	if nightscoutmodels.SetReadingType(nsModel) != "sgv" || nsModel.Mgdl == nil || *nsModel.Mgdl <= 0 || *nsModel.Mgdl > consts.MaxCGMErrorCode {
		return nil
	}
	return &nsutils.HTTPError{Status: http.StatusBadRequest, Column: "mgdl",
		Message: nsutils.BadDataBodyErrorWithHint(fmt.Sprintf("sgv %v is a CGM error code, not glucose", *nsModel.Mgdl)).Message}
}

// validateEntryDate refuses a reading dated well ahead of now, beyond a phone clock's error, as followers, Loop's and
// Trio's Nightscout CGM among them, show the newest reading as the current one
func validateEntryDate(nsModel nightscoutmodels.Entry) *nsutils.HTTPError {
	if date := nsModel.GetDate(); date != nil && consts.CheckReadingTime(*date) != nil {
		return nsutils.ErrFutureReading
	}
	return nil
}

// RowsKeepModel says its rows leave its model as it is, so a document is not decoded again for them (limitRows)
func (c EntriesCollection) RowsKeepModel() {}

// Rows are its reading, whose glucose is out of range when far outside real use, checked in mg/dL as it is stored
func (c EntriesCollection) Rows(nsModel nightscoutmodels.Entry) []sitedb.TableRow {
	return []sitedb.TableRow{{Table: "glucose_readings", Row: nightscoutmodels.EntryToCreate(nsModel, nightscoutmodels.ConverterContext{})}}
}

func validateEntryType(nsModel nightscoutmodels.Entry, dbModel *sitedb.GlucoseReading) *nsutils.HTTPError {
	if dbModel == nil {
		return nil
	}

	if nsModel.Type != nil && nsModel.Type.String() != dbModel.ReadingType {
		slog.Error("cannot change reading_type attribute on glucose reading", "existingReadingType", dbModel.ReadingType, "newReadingType", nsModel.Type.String())
		return nsutils.ErrCannotChangeType
	}

	return nil

}

func (c EntriesCollection) CreateModel(q *sitedb.Queries, ctx context.Context, nsModel nightscoutmodels.Entry, cc nightscoutmodels.ConverterContext, overrideIdentifier *string) (*sitedb.GlucoseReading, error) {
	createParams := nightscoutmodels.EntryToCreate(nsModel, cc)
	if overrideIdentifier != nil {
		createParams.ID = *overrideIdentifier
	}
	// The site DB takes any reading type, so an entry is written only with one the code knows
	if err := consts.CheckReadingType(createParams.ReadingType); err != nil {
		return nil, err
	}
	return q.CreateGlucoseReading(ctx, createParams)
}

// FallbackKey is a reading's date and type, whichever device sent it and whatever its _id, as Nightscout upserts an
// entry on its date and type: xDrip+ sends a careportal's BG Check back as its own meter reading, and Trio, with
// Nightscout as its CGM, uploads each reading it downloads under its own id and device
func (c EntriesCollection) FallbackKey() FallbackKey[nightscoutmodels.Entry, sitedb.GlucoseReading] {
	return FallbackKey[nightscoutmodels.Entry, sitedb.GlucoseReading]{
		search: func(q *sitedb.Queries, ctx context.Context, nsModel nightscoutmodels.Entry, limit int64) ([]*sitedb.GlucoseReading, error) {
			readingType := nightscoutmodels.SetReadingType(nsModel)
			return q.SearchGlucoseReadings(ctx, sitedb.SearchGlucoseReadingsParams{DateEQ: nsModel.Date.Int64p(), TypeEq: &readingType, Limit: limit})
		},
		fields: []KeyField[nightscoutmodels.Entry, sitedb.GlucoseReading]{
			sameDate[nightscoutmodels.Entry, sitedb.GlucoseReading](),
			{"type", func(sent nightscoutmodels.Entry, stored *sitedb.GlucoseReading) bool {
				return nightscoutmodels.SetReadingType(sent) == stored.ReadingType
			}},
		},
		whateverItsIdentifier: true,
	}
}

// Refreshes a reading sent again of its type, as Nightscout upserts a reading on its date and type: xDrip4iOS smooths
// and rebuilds readings by sending them again without their _id. As Nightscout $sets the fields sent, whoever sends
// them, their device too, an xDrip+ follower's copy of a looper's reading overwrites it.
func (c EntriesCollection) Refreshes(nsModel nightscoutmodels.Entry, stored *sitedb.GlucoseReading) bool {
	return nightscoutmodels.SetReadingType(nsModel) == stored.ReadingType
}

func (c EntriesCollection) GetModel(q *sitedb.Queries, ctx context.Context, identifier string, includeDeleted bool) (*sitedb.GlucoseReading, error) {
	return q.GetGlucoseReading(ctx, sitedb.GetGlucoseReadingParams{ID: identifier, IncludeDeleted: includeDeleted, EntriesOnly: true})
}

func (c EntriesCollection) GetModels(q *sitedb.Queries, ctx context.Context, ids []string, includeDeleted bool) ([]*sitedb.GlucoseReading, error) {
	idIn, _ := json.Marshal(ids)
	return q.GetGlucoseReadingsByIDs(ctx, sitedb.GetGlucoseReadingsByIDsParams{IDs: new(string(idIn)), IncludeDeleted: includeDeleted})
}

func (c EntriesCollection) Delete(q *sitedb.Queries, ctx context.Context, identifier string, permanent bool) (sql.Result, error) {
	if permanent {
		return q.HardDeleteGlucoseReading(ctx, sitedb.HardDeleteGlucoseReadingParams{ID: identifier})
	}
	return q.SoftDeleteGlucoseReading(ctx, sitedb.SoftDeleteGlucoseReadingParams{ID: identifier})
}

// HardDeleteType deletes the entries of the type for good, soft deleted ones too. A request deletes at most a search's
// worth, the newest first, and says how many: the rest are deleted by asking again.
func (c EntriesCollection) HardDeleteType(q *sitedb.Queries, ctx context.Context, typeString string) (sql.Result, error) {
	return q.HardDeleteGlucoseReadingsByType(ctx, sitedb.HardDeleteGlucoseReadingsByTypeParams{ReadingType: typeString, Limit: apiquery.MaxQueryLimit})
}

// RewriteModel keeps the reading's notes and reason, from the site, and how it was measured, which an entry does not have
func (c EntriesCollection) RewriteModel(q *sitedb.Queries, ctx context.Context, nsModel nightscoutmodels.Entry, _ map[string]any, stored *sitedb.GlucoseReading, cc nightscoutmodels.ConverterContext) (*sitedb.GlucoseReading, error) {
	params := nightscoutmodels.EntryToCreate(nsModel, cc)
	params.ID, params.Notes, params.Reason, params.MeasurementMethod = stored.ID, stored.Notes, stored.Reason, stored.MeasurementMethod
	if err := consts.CheckReadingType(params.ReadingType); err != nil {
		return nil, err
	}
	return q.RewriteGlucoseReading(ctx, sitedb.RewriteGlucoseReadingParams(params))
}

func (c EntriesCollection) AscendingIDs(q *sitedb.Queries, ctx context.Context, query nsquery.Query) ([]string, error) {
	return q.GlucoseReadingAscendingIDs(ctx, nsquery.GlucoseAscending(query))
}

func (c EntriesCollection) SortedIDs(q *sitedb.Queries, ctx context.Context, query nsquery.Query) ([]string, error) {
	return q.GlucoseReadingSortedIDs(ctx, nsquery.GlucoseSorted(query))
}

func (c EntriesCollection) HistoryIDs(q *sitedb.Queries, ctx context.Context, since, limit int64) ([]string, error) {
	return q.GlucoseReadingHistoryIDs(ctx, sitedb.GlucoseReadingHistoryIDsParams{Since: since, Limit: limit})
}

// SearchModels are the entries: a treatment's glucose is the treatment's, as Nightscout keeps it, not an entry a loop
// would take for a CGM reading
func (c EntriesCollection) SearchModels(q *sitedb.Queries, ctx context.Context, query nsquery.Query) ([]*sitedb.GlucoseReading, error) {
	if !query.HasFilters {
		params := nsquery.GlucoseAll(query)
		params.EntriesOnly = true
		return q.AllGlucoseReadings(ctx, params)
	}
	params := nsquery.GlucoseSearch(query)
	params.EntriesOnly = true
	return q.SearchGlucoseReadings(ctx, params)
}

// SearchDocuments are the entries SearchModels finds, with only the columns their documents write, for a search
func (c EntriesCollection) SearchDocuments(q *sitedb.Queries, ctx context.Context, query nsquery.Query) ([]*sitedb.GlucoseReading, error) {
	if !query.HasFilters {
		rows, err := q.AllEntries(ctx, nsquery.EntriesAll(query))
		return readings(rows, sitedb.EntryFromAll), err
	}
	rows, err := q.SearchEntries(ctx, nsquery.EntriesSearch(query))
	return readings(rows, sitedb.EntryFromSearch), err
}

// readings are the rows as readings, made in one slice
func readings[R any](rows []*R, reading func(R) sitedb.GlucoseReading) []*sitedb.GlucoseReading {
	values, readings := make([]sitedb.GlucoseReading, len(rows)), make([]*sitedb.GlucoseReading, len(rows))
	for i, row := range rows {
		values[i] = reading(*row)
		readings[i] = &values[i]
	}
	return readings
}
