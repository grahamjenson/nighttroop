package sitecollections

import (
	"context"
	"fmt"
	"math"
	"slices"
	"time"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/retention"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/models/nightscoutmodels"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/sugarql"
)

// coldKinds are the tables whose cold events are records the Review page and the Interventions report list, each with
// the IDs of its rows from a time to another, deleted ones too, so an event whose row is still there is not read again
var coldKinds = map[string]func(ctx context.Context, q *sitedb.Queries, from, to int64) ([]string, error){
	"insulin_doses": func(ctx context.Context, q *sitedb.Queries, from, to int64) ([]string, error) {
		rows, err := q.SearchInsulinDoses(ctx, sitedb.SearchInsulinDosesParams{DateGTE: &from, DateLT: &to, IncludeDeleted: new(true), Limit: reviewRows})
		return idsOf(rows, func(row *sitedb.InsulinDose) string { return row.ID }), err
	},
	"food_intakes": func(ctx context.Context, q *sitedb.Queries, from, to int64) ([]string, error) {
		rows, err := q.SearchFoodIntakes(ctx, sitedb.SearchFoodIntakesParams{DateGTE: &from, DateLT: &to, IncludeDeleted: new(true), Limit: reviewRows})
		return idsOf(rows, func(row *sitedb.FoodIntake) string { return row.ID }), err
	},
	"temp_targets": func(ctx context.Context, q *sitedb.Queries, from, to int64) ([]string, error) {
		rows, err := q.SearchTempTargets(ctx, sitedb.SearchTempTargetsParams{DateGTE: &from, DateLT: &to, IncludeDeleted: new(true), Limit: reviewRows})
		return idsOf(rows, func(row *sitedb.TempTarget) string { return row.ID }), err
	},
	"profile_switches": func(ctx context.Context, q *sitedb.Queries, from, to int64) ([]string, error) {
		rows, err := q.SearchProfileSwitches(ctx, sitedb.SearchProfileSwitchesParams{DateGTE: &from, DateLT: &to, IncludeDeleted: new(true), Limit: reviewRows})
		return idsOf(rows, func(row *sitedb.ProfileSwitch) string { return row.ID }), err
	},
}

func idsOf[T any](rows []*T, id func(*T) string) []string {
	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = id(row)
	}
	return ids
}

// withColdDays adds to the series what its time before now has only in cold days, and is the records of that time,
// by their table, that have no row:
//   - IOB and COB from before the device reports kept (db.DeviceReportsKeptFor), as those are deleted after;
//   - where the server deletes rows, from before the hot days: the glucose, the doses a person gave and the carbs, the
//     site changes, and the records, as the rows of those days are deleted once their days are packaged.
func withColdDays(ctx context.Context, siteContext *httputils.SiteContext, series *sugarql.Series, now time.Time) (map[string][]map[string]any, error) {
	q, from, to := siteContext.SiteDB.Queries(), series.From().UnixMilli(), series.To().UnixMilli()
	for metric, of := range map[string]retention.Series{sugarql.IOB: retention.IOB, sugarql.COB: retention.COB} {
		start := from - from%of.Step.Milliseconds()
		values, err := db.ColdSeries(ctx, q, of, start, min(to, now.Add(-db.DeviceReportsKeptFor).UnixMilli()))
		if err != nil {
			return nil, err
		}
		for i, value := range values {
			if !math.IsNaN(value) {
				series.Set(metric, time.UnixMilli(start+int64(i)*of.Step.Milliseconds()), value)
			}
		}
	}
	cfg := siteContext.Config
	if cfg == nil || !cfg.RetentionDeleteRows {
		return nil, nil
	}
	if to = min(to, retention.HotSince(now, cfg.RetentionHotDays).UnixMilli()); from >= to {
		return nil, nil
	}
	readings, err := db.ColdGlucoseReadings(ctx, q, from, to, reviewRows*12, true, func(int64, float64) bool { return true })
	if err != nil {
		return nil, err
	}
	for _, reading := range readings {
		series.Set(sugarql.GlucoseReading, time.UnixMilli(reading.OccurredAt), reading.Mgdl)
	}
	rows := map[string]bool{}
	for _, ids := range coldKinds {
		of, err := ids(ctx, q, from, to)
		if err != nil {
			return nil, err
		}
		for _, id := range of {
			rows[id] = true
		}
	}
	changes := []string{string(nightscoutmodels.SiteChange), string(nightscoutmodels.CannulaFill)}
	records := map[string][]map[string]any{}
	events, err := db.ColdEvents(ctx, q, from, to, reviewRows*len(coldKinds), true, func(event map[string]any) bool {
		_, listed := coldKinds[event["k"].(string)]
		return (listed && !rows[event["id"].(string)]) || (event["k"] == "event_groups" && slices.Contains(changes, fmt.Sprint(event["group_type"])))
	})
	for _, event := range events {
		at, table := time.UnixMilli(db.EventAt(event)), event["k"].(string)
		dose, _ := event["dose"].(float64)
		carbs, _ := event["carbs"].(float64)
		switch {
		case table == "event_groups":
			series.Add(sugarql.SiteChange, at, 1)
			continue
		case table == "insulin_doses":
			series.Add(sugarql.Insulin, at, dose)
		case table == "food_intakes" && carbs > 0:
			series.Add(sugarql.Carbs, at, carbs)
		}
		records[table] = append(records[table], event)
	}
	return records, err
}

// coldRows are the cold records of a table from since up to until, in ms, as its rows, the times they were written
// being when they happened
func coldRows[T any](records map[string][]map[string]any, table string, since, until int64) []*T {
	var rows []*T
	for _, event := range records[table] {
		if at := db.EventAt(event); at < since || at > until {
			continue
		}
		row := new(T)
		db.RowOf(table, event, row)
		rows = append(rows, row)
	}
	return rows
}
