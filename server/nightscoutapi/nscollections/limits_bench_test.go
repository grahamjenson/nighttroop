package nscollections

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

// withinLimitsOf checks a document of a collection against its columns' limits, as each create, replace and merge does
func withinLimitsOf[NS SharedNSFields, DM SharedDBFields](t testing.TB, c Collection[NS, DM], body string) func() {
	var data map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &data))
	var left leftOut
	nsModel, herr := c.decode(data, &left)
	require.Nil(t, herr)
	return func() {
		if _, herr := c.withinLimits(data, nsModel, &left); herr != nil || len(left) > 0 {
			t.Fatal("the document is not all within its limits")
		}
	}
}

// Documents all within their limits, as nearly every one written is: an entry as xDrip+ uploads it, and a temp basal
// as Loop does
var (
	inRangeEntry = `{"type": "sgv", "sgv": 120, "date": 1700000000000, "dateString": "2023-11-14T22:13:20.000Z",
		"direction": "Flat", "noise": 1, "filtered": 120000, "unfiltered": 121000, "rssi": 100, "device": "xDrip-DexcomG6", "utcOffset": 780}`
	inRangeTempBasal = `{"eventType": "Temp Basal", "created_at": "2023-11-14T22:13:20.000Z", "duration": 30, "absolute": 0.85,
		"rate": 0.85, "temp": "absolute", "enteredBy": "loop://iPhone", "syncIdentifier": "74656d70426173616c20302e3835", "insulinType": "Humalog"}`
)

func BenchmarkWithinLimits(b *testing.B) {
	for name, check := range map[string]func(){
		"entry":      withinLimitsOf(b, entries, inRangeEntry),
		"temp basal": withinLimitsOf(b, treatments, inRangeTempBasal),
	} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				check()
			}
		})
	}
}

// A document all within its limits is checked without giving each of its values a key: under 200 allocations, most of
// them the copy of the document its rows are made from, where an entry took 238 and a temp basal 351
// (BenchmarkWithinLimits)
func TestWithinLimitsAllocatesLittleInRange(t *testing.T) {
	require.Less(t, testing.AllocsPerRun(20, withinLimitsOf(t, entries, inRangeEntry)), 200.0, "entry")
	require.Less(t, testing.AllocsPerRun(20, withinLimitsOf(t, treatments, inRangeTempBasal)), 200.0, "temp basal")
}
