package nscollections

import (
	"testing"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/server/nightscoutapi/nsquery"
	"nighttroop.t1d.nz/utils/consts"
)

// A search reads only the columns an entry's document writes: each document it finds, with every column set, is the
// one read with all its columns, as API v1 and v3 write them, deleted ones too
func TestSearchEntriesWriteWhatTheirRowsHave(t *testing.T) {
	siteContext := siteWithPages(t, 0)
	q := siteContext.SiteDB.Queries()
	for i, readingType := range []string{"sgv", "mbg", "sgv"} {
		reading := sitedb.CreateGlucoseReadingParams{ID: readingType + string(rune('a'+i)), Mgdl: 123, ReadingType: readingType,
			Units: new(consts.UnitsMMOLL), MeasurementMethod: new("cgm"), Delta: new(-2.5), Trend: new(int64(4)), Noise: new(1.4),
			Filtered: new(120000.0), Unfiltered: new(121000.0), Rssi: new(-80.0), IsCalibration: new(true),
			SensorMgdlAtPairing: new(118.0), Notes: new("notes"), Reason: new("reason"), UtcOffsetMinutes: new(int64(780)),
			OccurredAt: 1_700_000_000_000 + int64(i)*300_000, CreatedByAppName: new("xDrip+"), CreatedByDeviceName: new("phone"),
			CreatedByIdentityName: "test", CreatedByIdentityID: new(int64(1))}
		_, err := q.CreateGlucoseReading(t.Context(), reading)
		require.NoError(t, err)
	}
	_, err := q.SoftDeleteGlucoseReading(t.Context(), sitedb.SoftDeleteGlucoseReadingParams{ID: "sgvc"})
	require.NoError(t, err)

	entries := NewEntriesCollection()
	since := int64(1_600_000_000_000)
	for _, query := range []nsquery.Query{{Limit: 10, IncludeDeleted: true}, {Limit: 10, IncludeDeleted: true, DateGTE: &since, HasFilters: true}} {
		docs, httpErr := entries.Search(t.Context(), siteContext, query)
		require.Nil(t, httpErr)
		require.Len(t, docs, 3)
		for _, doc := range docs {
			whole, httpErr := entries.Get(t.Context(), siteContext, doc.Identifier(), nsquery.Query{IncludeDeleted: true})
			require.Nil(t, httpErr)
			require.Equal(t, whole.Fields(false), doc.Fields(false))
			require.Equal(t, whole.Fields(true), doc.Fields(true))
		}
	}
}
