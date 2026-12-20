package nscollections

import (
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/server/nightscoutapi/nsquery"
	"nighttroop.t1d.nz/server/nightscoutapi/nsutils"
)

// A day of entries (288) searched by date and written as API v1 writes them, as a follower asks for each few minutes.
// Run with go test -run XXX -bench SearchDayOfEntries ./server/nightscoutapi/nscollections
func BenchmarkSearchDayOfEntries(b *testing.B) {
	siteContext := siteWithPages(b, 288)
	since := int64(1_700_000_000_000)
	entries := NewEntriesCollection()
	b.ReportAllocs()
	for b.Loop() {
		docs, err := entries.Search(b.Context(), siteContext, nsquery.Query{Limit: 288, DateGTE: &since, HasFilters: true})
		require.Nil(b, err)
		require.Len(b, docs, 288)
		nsutils.WriteRecordsV1(httptest.NewRecorder(), docs, nil)
	}
}
