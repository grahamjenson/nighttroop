package db_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils/testutils"
)

// BenchmarkColdDaysRange reads the cold days of a kind in a range of dates, as a Nightscout search of entries or
// treatments that reaches back before the hot days does, a few days at a time, for each kind it reads. Each run binds
// another kind and other dates, which must not make SQLite prepare the query again.
// Run with go test -run XXX -bench ColdDaysRange ./data/db
func BenchmarkColdDaysRange(b *testing.B) {
	_, _, site := testutils.NewControlDBWithSite(b)
	ctx := b.Context()
	tx, err := site.SiteDB.SQLiteDB.BeginTx(ctx, nil)
	require.NoError(b, err)
	insert := site.SiteDB.QueriesWithTx(tx)
	kinds := []string{"glucose", "events", "doses"}
	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	date := func(day int) string { return start.AddDate(0, 0, day).Format(time.DateOnly) }
	// A year of days of each kind
	for day := range 365 {
		for _, kind := range kinds {
			require.NoError(b, insert.UpsertColdDay(ctx, sitedb.UpsertColdDayParams{Kind: kind, Date: date(day), Body: []byte{1}}))
		}
	}
	require.NoError(b, tx.Commit())
	q := site.SiteDB.Queries()

	b.Run("newest first", func(b *testing.B) {
		i := 0
		for b.Loop() {
			i++
			days, err := q.ColdDaysNewestFirst(ctx, sitedb.ColdDaysNewestFirstParams{Kind: kinds[i%3], FromDate: date(i % 300), ToDate: date(i%300 + 2), Limit: 3})
			require.NoError(b, err)
			require.Len(b, days, 3)
		}
	})
	b.Run("oldest first", func(b *testing.B) {
		i := 0
		for b.Loop() {
			i++
			days, err := q.ColdDaysOldestFirst(ctx, sitedb.ColdDaysOldestFirstParams{Kind: kinds[i%3], FromDate: date(i % 300), ToDate: date(i%300 + 2), Limit: 3})
			require.NoError(b, err)
			require.Len(b, days, 3)
		}
	})
}
