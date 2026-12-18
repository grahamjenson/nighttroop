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
	inRangeDeviceStatus = `{"device": "loop://iPhone", "created_at": "2023-11-14T22:13:20.000Z", "uploader": {"battery": 80, "name": "iPhone"},
		"pump": {"battery": {"percent": 75}, "reservoir": 150.5, "clock": "2023-11-14T22:13:00Z", "suspended": false},
		"loop": {"iob": {"iob": 1.2}, "cob": {"cob": 15}, "predicted": {"startDate": "2023-11-14T22:13:00Z", "values": [120, 122, 125]}},
		"override": {"active": false}, "utcOffset": 780}`
	inRangeTempBasal = `{"eventType": "Temp Basal", "created_at": "2023-11-14T22:13:20.000Z", "duration": 30, "absolute": 0.85,
		"rate": 0.85, "temp": "absolute", "enteredBy": "loop://iPhone", "syncIdentifier": "74656d70426173616c20302e3835", "insulinType": "Humalog"}`
)

func BenchmarkWithinLimits(b *testing.B) {
	for name, check := range map[string]func(){
		"entry":         withinLimitsOf(b, entries, inRangeEntry),
		"device status": withinLimitsOf(b, deviceStatuses, inRangeDeviceStatus),
		"temp basal":    withinLimitsOf(b, treatments, inRangeTempBasal),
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
// them the copy of the document its rows are made from, where an entry took 238 and a temp basal 351. An entry and a
// device status make their rows from their model, with no copy, so under 60, where they took 119 and 159
// (BenchmarkWithinLimits)
func TestWithinLimitsAllocatesLittleInRange(t *testing.T) {
	require.Less(t, testing.AllocsPerRun(20, withinLimitsOf(t, entries, inRangeEntry)), 60.0, "entry")
	require.Less(t, testing.AllocsPerRun(20, withinLimitsOf(t, deviceStatuses, inRangeDeviceStatus)), 60.0, "device status")
	require.Less(t, testing.AllocsPerRun(20, withinLimitsOf(t, treatments, inRangeTempBasal)), 200.0, "temp basal")
}

// An entry's and a device status's rows are made from the model decoded, not from a copy decoded again
// (rowsKeepModel), so making them must leave the model as it was: here with values in and out of their limits
func TestRowsKeepTheModel(t *testing.T) {
	outOfRangeEntry := `{"type": "sgv", "sgv": 5000, "date": 1700000000000, "direction": "Flat", "noise": -1, "rssi": 1e300}`
	outOfRangeStatus := `{"uploaderBattery": 101, "pump": {"battery": {"percent": -1, "string": "normal"}, "reservoir": -5,
		"status": {"suspended": true}}, "uploader": {"battery": -100, "isCharging": true}}`
	entryRows, statusRows := rowsKeep(t, entries), rowsKeep(t, deviceStatuses)
	for _, tt := range []struct {
		name, body string
		rowsKeep   func(string) (before, after string)
	}{
		{"entry in range", inRangeEntry, entryRows},
		{"entry out of range", outOfRangeEntry, entryRows},
		{"device status in range", inRangeDeviceStatus, statusRows},
		{"device status out of range", outOfRangeStatus, statusRows},
	} {
		before, after := tt.rowsKeep(tt.body)
		require.JSONEq(t, before, after, tt.name)
	}
	_, keeps := any(treatments.db).(rowsKeepModel)
	require.False(t, keeps, "a treatment's rows give it its events, so they are of a model of their own")
}

// rowsKeep is a collection's model of a document as JSON before and after its rows are made
func rowsKeep[NS SharedNSFields, DM SharedDBFields](t *testing.T, c Collection[NS, DM]) func(string) (string, string) {
	_, keeps := any(c.db).(rowsKeepModel)
	require.True(t, keeps, c.db.Name())
	return func(body string) (string, string) {
		var nsModel NS
		require.NoError(t, json.Unmarshal([]byte(body), &nsModel))
		before, err := json.Marshal(nsModel)
		require.NoError(t, err)
		c.limitRows(nil, nsModel)
		after, err := json.Marshal(nsModel)
		require.NoError(t, err)
		return string(before), string(after)
	}
}
