package nsquery

import (
	"net/url"
	"testing"
)

// BenchmarkParseQueryValues is the query of each Nightscout search: the newest entry, as a watch face asks for, a
// follower's day of entries, and an AAPS v3 history
func BenchmarkParseQueryValues(b *testing.B) {
	queries := map[string]string{
		"newest":   "count=1",
		"follower": "count=600&find[dateString][$gte]=2026-12-10T00:00:00.000Z&find[type][$ne]=cal",
		"history":  "sort$desc=date&limit=500&date$gt=1780000000000&fields=_all",
	}
	for name, query := range queries {
		values, err := url.ParseQuery(query)
		if err != nil {
			b.Fatal(err)
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := ParseQueryValues(values); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
