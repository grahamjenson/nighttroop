package nscollections

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

// Documents sent with a date and no utcOffset, as most uploads are: an entry as xDrip+ and as Loop upload it, and a
// device status as AAPS, as Trio and as xDrip+ upload it
var (
	noOffsetEntry     = `{"type": "sgv", "sgv": 120, "date": 1700000000000, "dateString": "2023-11-14T22:13:20.000Z", "direction": "Flat", "noise": 1, "filtered": 120000, "unfiltered": 121000, "rssi": 100, "device": "xDrip-DexcomG6"}`
	noOffsetLoopEntry = `{"type": "sgv", "sgv": 6.1, "units": "mmol", "dateString": "2023-11-14T22:13:20Z", "trend": 4, "device": "loop://iPhone", "id": "ABC-123"}`
	noOffsetAAPS      = `{"date": 1700000000000, "created_at": "2023-11-14T22:13:20.000Z", "device": "openaps://samsung SM-G991B", "app": "AAPS", "uploaderBattery": 77, "isCharging": false,
		"pump": {"clock": "2023-11-14T22:13:20.000Z", "reservoir": 101.5, "battery": {"percent": 80}, "status": {"status": "normal", "timestamp": "2023-11-14T22:13:00.000Z"}, "extended": {"Version": "3.2.0.4", "ActiveProfile": "Day"}},
		"openaps": {"iob": {"iob": 1.25, "basaliob": 0.4, "activity": 0.01, "time": "2023-11-14T22:13:20.000Z"},
			"suggested": {"temp": "absolute", "bg": 120, "tick": "+2", "eventualBG": 110, "targetBG": 100, "insulinReq": 0.1, "COB": 12, "IOB": 1.25, "reason": "COB: 12, Dev: 5, BGI: -1", "predBGs": {"IOB": [120, 118, 116, 114], "ZT": [120, 117, 113, 110]}, "timestamp": "2023-11-14T22:13:20.000Z"},
			"enacted": {"temp": "absolute", "bg": 120, "rate": 0.6, "duration": 30, "received": true, "timestamp": "2023-11-14T22:13:20.000Z"}},
		"configuration": {"insulin": 5, "sens": 3}}`
	noOffsetTrio = `{"created_at": "2023-11-14T22:13:20Z", "device": "Trio", "uploader": {"batteryVoltage": null, "battery": 54}, "pump": {"clock": "2023-11-14T22:13:20Z", "reservoir": 80, "status": {"status": "normal", "bolusing": false, "suspended": false}},
		"openaps": {"iob": {"iob": 0.5, "time": "2023-11-14T22:13:20Z"}, "version": "0.2.3"}}`
	noOffsetXDrip = `{"device": "xDrip-DexcomG6", "uploader": {"battery": 62, "type": "PHONE"}, "created_at": "2023-11-14T22:13:20.000Z"}`
)

// offsetGiven is a document of a collection, sent with a date and no utcOffset, given the offset 780 as each create,
// replace and merge gives it the site's, and the document decoded again from its data, which then has the offset
func offsetGiven[NS SharedNSFields, DM SharedDBFields](t testing.TB, c Collection[NS, DM], body string) (given, decodedAgain NS) {
	var data map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &data))
	sent, herr := c.decode(data, &leftOut{})
	require.Nil(t, herr)
	require.Nil(t, sent.GetUtcOffsetMinutes())
	given, err := withUtcOffset(data, sent, func(int64) int64 { return 780 })
	require.NoError(t, err)
	require.EqualValues(t, 780, *given.GetUtcOffsetMinutes())
	require.EqualValues(t, 780, data["utcOffset"], "the data has the offset, for what reads it after")
	decodedAgain, herr = c.decode(data, &leftOut{})
	require.Nil(t, herr)
	return given, decodedAgain
}

// An entry or a device status sent with a date and no utcOffset is given the site's offset at its date without being
// decoded again, and is the model that decoding it again with the offset gives, as was done before. A treatment is
// still decoded again, as it keeps what was sent, with the offset.
func TestWithUtcOffsetIsTheModelDecodedWithTheOffset(t *testing.T) {
	for name, body := range map[string]string{"xDrip+": noOffsetEntry, "Loop": noOffsetLoopEntry} {
		given, decodedAgain := offsetGiven(t, entries, body)
		require.Equal(t, decodedAgain, given, "entry of "+name)
	}
	for name, body := range map[string]string{"AAPS": noOffsetAAPS, "Trio": noOffsetTrio, "xDrip+": noOffsetXDrip} {
		given, decodedAgain := offsetGiven(t, deviceStatuses, body)
		require.Equal(t, decodedAgain, given, "device status of "+name)
	}
	given, decodedAgain := offsetGiven(t, treatments, inRangeTempBasal)
	require.Equal(t, decodedAgain, given)
	require.Contains(t, given.SentJSON, `"utcOffset":780`)
}

// Giving an entry or a device status its offset is no second decode of it, which took 138 allocations for the entry
// and 373 for the AAPS device status (BenchmarkWithUtcOffset)
func TestWithUtcOffsetDoesNotDecodeAgain(t *testing.T) {
	for name, allocs := range map[string]float64{
		"entry":         offsetAllocs(t, entries, noOffsetEntry),
		"device status": offsetAllocs(t, deviceStatuses, noOffsetAAPS),
	} {
		require.Less(t, allocs, 10.0, name)
	}
}

// offsetAllocs is how many allocations giving a document of a collection its offset takes
func offsetAllocs[NS SharedNSFields, DM SharedDBFields](t testing.TB, c Collection[NS, DM], body string) float64 {
	var data map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &data))
	sent, herr := c.decode(data, &leftOut{})
	require.Nil(t, herr)
	return testing.AllocsPerRun(20, func() {
		delete(data, "utcOffset")
		if _, err := withUtcOffset(data, sent, func(int64) int64 { return 780 }); err != nil {
			t.Fatal(err)
		}
	})
}

// BenchmarkWithUtcOffset gives an AAPS device status sent with no utcOffset the site's
func BenchmarkWithUtcOffset(b *testing.B) {
	var data map[string]any
	require.NoError(b, json.Unmarshal([]byte(noOffsetAAPS), &data))
	sent, herr := deviceStatuses.decode(data, &leftOut{})
	require.Nil(b, herr)
	b.ReportAllocs()
	for b.Loop() {
		delete(data, "utcOffset")
		if _, err := withUtcOffset(data, sent, func(int64) int64 { return 780 }); err != nil {
			b.Fatal(err)
		}
	}
}
