package nscollections

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"maps"
	"math"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/models/nightscoutmodels"
	"nighttroop.t1d.nz/server/nightscoutapi/nsutils"
	"nighttroop.t1d.nz/utils"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/settings"
	"nighttroop.t1d.nz/utils/types"
)

// fieldsDocument is a document made of its fields
type fieldsDocument struct {
	id                   string
	modified, occurredAt int64
	fields               map[string]any
}

func (d fieldsDocument) Identifier() string         { return d.id }
func (d fieldsDocument) Modified() int64            { return d.modified }
func (d fieldsDocument) OccurredAt() int64          { return d.occurredAt }
func (d fieldsDocument) Fields(bool) map[string]any { return maps.Clone(d.fields) }
func (d fieldsDocument) JSON(_ bool, only []string) json.RawMessage {
	fields := d.Fields(true)
	if len(only) > 0 {
		maps.DeleteFunc(fields, func(name string, _ any) bool { return !slices.Contains(only, name) })
	}
	raw, _ := json.Marshal(fields)
	return raw
}
func (d fieldsDocument) AppendJSON(dst []byte, v3 bool, only []string) []byte {
	return append(dst, d.JSON(v3, only)...)
}

// mmolSite is a site whose settings write glucose in mmol/L
func mmolSite() *httputils.SiteContext {
	return &httputils.SiteContext{SiteID: "abcdefgh", SiteModel: &controldb.Site{ID: "abcdefgh", SettingsJson: settings.StoredOf(settings.Settings{Units: new(consts.UnitsMMOLL)})}}
}

// dayOfEntries are a day of CGM readings, five minutes apart, as documents
func dayOfEntries() []nsutils.Document {
	siteContext := mmolSite()
	entries := NewEntriesCollection().(Collection[nightscoutmodels.Entry, sitedb.GlucoseReading])
	documents := make([]nsutils.Document, 0, 288)
	for i := range int64(288) {
		delta, noise, trend, device, utcOffset := float64(i%7)-3, 1.0, int64(4), "xDrip-DexcomG6", int64(780)
		occurredAt := 1_700_000_000_000 + i*300_000
		documents = append(documents, entries.document(&sitedb.GlucoseReading{ID: "0123456789abcdef01234567", Mgdl: 100 + float64(i%50),
			ReadingType: "sgv", Delta: &delta, Trend: &trend, Noise: &noise, CreatedByDeviceName: &device,
			UtcOffsetMinutes: &utcOffset, OccurredAt: occurredAt, CreatedAt: occurredAt, UpdatedAt: occurredAt, CreatedByIdentityName: "xdrip"}, siteContext))
	}
	return documents
}

// A 288 entry /api/v1/entries search response, as its documents are written
func BenchmarkWriteRecordsV1Entries(b *testing.B) {
	documents := dayOfEntries()
	b.ReportAllocs()
	for b.Loop() {
		nsutils.WriteRecordsV1(httptest.NewRecorder(), documents, nil)
	}
}

// A treatment as AAPS sends a temp basal, written as a search writes each of its documents
func BenchmarkAppendJSONTreatment(b *testing.B) {
	treatment := stored[nightscoutmodels.Treatment]{meta: meta{id: "a", occurredAt: 1794512149000, utcOffset: 780, subject: "b"},
		model: model[nightscoutmodels.Treatment](b, `{"eventType":"Temp Basal","rate":0.85,"absolute":0.85,"duration":30,`+
			`"enteredBy":"AAPS","pumpId":123456,"pumpType":"OMNIPOD_DASH","pumpSerial":"abc123","isValid":true}`)}
	b.ReportAllocs()
	written := make([]byte, 0, 4096)
	for b.Loop() {
		written = treatment.AppendJSON(written[:0], false, nil)
	}
}

// A search's response takes few allocations for each of its documents to write: 2, where the 25 of API v1 and 31 of
// API v3 took a third of the time it was written in (BenchmarkWriteRecordsV1Entries). A document is not copied to be
// written, its units label is not quoted again, and its model's JSON is written to a buffer used again.
func TestWriteRecordsAllocatesLittle(t *testing.T) {
	documents := dayOfEntries()
	for name, write := range map[string]func(){
		"v1": func() { nsutils.WriteRecordsV1(httptest.NewRecorder(), documents, nil) },
		"v3": func() { nsutils.WriteRecordsV3(httptest.NewRecorder(), documents, nil) },
	} {
		require.Less(t, testing.AllocsPerRun(20, write)/float64(len(documents)), 3.0, name)
	}
}

// A model's JSON, as a reader writes it to its buffer, is the bytes json.Marshal writes, and nil when json.Marshal
// cannot write it: the same reader writes each model, so a model written after another has none of the other's JSON
func TestReaderMarshalIsJSONMarshal(t *testing.T) {
	models := []any{nil, math.Inf(1), map[string]any{"a": func() {}}, "<\u2028>"}
	for _, document := range testDocuments(t) {
		var model any
		switch s := document.(type) {
		case *stored[nightscoutmodels.Entry]:
			model = &s.model
		case *stored[nightscoutmodels.Treatment]:
			model = &s.model
		case *stored[nightscoutmodels.DeviceStatus]:
			model = &s.model
		case *stored[setting]:
			model = &s.model
		case *stored[json.RawMessage]:
			model = &s.model
		}
		if forV3, ok := model.(interface{ V3() any }); ok {
			models = append(models, forV3.V3())
		}
		if value, ok := model.(interface{ JSONValue() any }); ok {
			models = append(models, value.JSONValue())
		}
		models = append(models, model)
	}
	read := new(reader)
	for _, model := range append(models, models...) {
		want, err := json.Marshal(model)
		got := read.marshal(model)
		require.Equal(t, string(want), string(got), "%#v", model)
		require.Equal(t, err != nil, got == nil, "%#v", model)
	}
}

// A document's time aliases are each written from when it happened, in milliseconds or as toISOString writes it, in
// UTC with three fractional digits, whatever its offset; one Nighttroop makes up is left out of API v3, and one only
// read out of both
func TestDocumentTimeAliases(t *testing.T) {
	treatment := stored[nightscoutmodels.Treatment]{meta: meta{id: "a", occurredAt: 1794512149000, utcOffset: 780, subject: "b"},
		model: model[nightscoutmodels.Treatment](t, `{"eventType":"Note"}`)}
	require.Equal(t, `{"_id":"a","created_at":"2026-11-12T19:35:49.000Z","date":1794512149000,"eventType":"Note",`+
		`"timestamp":"2026-11-12T19:35:49.000Z","utcOffset":780}`, string(treatment.JSON(false, nil)))
	require.Equal(t, `{"created_at":"2026-11-12T19:35:49.000Z","date":1794512149000,"eventType":"Note","identifier":"a",`+
		`"isReadOnly":false,"isValid":true,"srvCreated":0,"srvModified":0,"subject":"b","utcOffset":780}`, string(treatment.JSON(true, nil)))
}

// mapFields are a document's fields as they were made before they were written from its model's JSON: by reading the
// JSON back as a map, and setting the server's fields over it
func mapFields[NS any](s stored[NS], v3 bool, only []string) map[string]any {
	out, _ := utils.ToMap(&s.model)
	if units, ok := out["units"].(string); ok && s.unitsLabels[units] != "" {
		out["units"] = s.unitsLabels[units]
	}
	if out == nil {
		out = map[string]any{}
	}
	if timed, ok := any(s.model).(interface{ TimeAliases() types.TimeAliases }); ok {
		for _, alias := range timed.TimeAliases() {
			if alias.Writes(v3) && alias.Millis {
				out[alias.Name] = s.occurredAt
			} else if alias.Writes(v3) {
				out[alias.Name] = types.ISOString(time.UnixMilli(s.occurredAt))
			}
		}
	}
	out["created_at"] = types.ISOString(time.UnixMilli(s.occurredAt))
	out["utcOffset"] = s.utcOffset
	if v3 {
		out["identifier"], out["date"], out["srvCreated"], out["srvModified"] = s.id, s.occurredAt, s.srvCreated, s.srvModified
		out["subject"], out["isValid"], out["isReadOnly"] = s.subject, s.deletedAt == nil, false
		delete(out, "_id")
	} else {
		out["_id"] = s.id
		delete(out, "identifier")
	}
	if len(only) == 0 {
		return out
	}
	projected := map[string]any{}
	for _, field := range only {
		if value, ok := out[field]; ok && field != "_id" {
			projected[field] = value
		}
	}
	return projected
}

// written is a value as the API writes it
func written(t *testing.T, value any) string {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	require.NoError(t, encoder.Encode(value))
	return out.String()
}

// model is a Nightscout model read from JSON as a client sends it
func model[NS any](t testing.TB, sent string) NS {
	var out NS
	require.NoError(t, json.Unmarshal([]byte(sent), &out))
	return out
}

// testDocuments are documents of each kind, with HTML, escapes, nested objects, numbers and units to write
func testDocuments(t *testing.T) map[string]nsutils.Document {
	m := meta{id: "0123456789abcdef01234567", srvCreated: 1_700_000_001_000, srvModified: 1_700_000_002_000,
		occurredAt: 1_700_000_000_000, utcOffset: 780, subject: "Tom & <Jerry> \u2028 é"}
	deleted := m
	deleted.deletedAt = new(int64(1_700_000_003_000))
	return map[string]nsutils.Document{
		"entry": dayOfEntries()[0],
		"entry with every field": &stored[nightscoutmodels.Entry]{meta: m, unitsLabels: nightscoutUnits, model: model[nightscoutmodels.Entry](t,
			`{"_id":"x","identifier":"y","type":"mbg","sgv":120,"mbg":121,"direction":"Flat","trend":4,"delta":-1.5,"units":"mg/dL",`+
				`"filtered":1000,"unfiltered":0,"rssi":-80,"noise":1,"isCalibration":true,"sensorMgdlAtPairing":118,`+
				`"date":1700000000000,"utcOffset":60,"device":"<b>pump</b>","app":"AAPS","subject":"Tom & \u2028"}`)},
		"labelled units": &stored[nightscoutmodels.Treatment]{meta: m, unitsLabels: map[string]string{"mg/dL": "mg/dl"},
			model: model[nightscoutmodels.Treatment](t, `{"eventType":"BG Check","glucose":5.5,"units":"mg/dl","glucoseType":"Finger"}`)},
		"treatment": &stored[nightscoutmodels.Treatment]{meta: deleted, model: model[nightscoutmodels.Treatment](t,
			`{"_id":"x","identifier":"y","eventType":"Meal Bolus","insulin":1.25,"carbs":30,"notes":"<b>pie</b> & \u2028\t\b chips","created_at":"2020-01-01T00:00:00Z","utcOffset":60}`)},
		"device status": &stored[nightscoutmodels.DeviceStatus]{meta: m, model: model[nightscoutmodels.DeviceStatus](t,
			`{"device":"openaps://phone","openaps":{"iob":{"iob":1.50,"time":1700000000000,"big":12345678901234567},"z":{"b":[1,2.0,3e2],"a":"<"}},"pump":{"battery":{"percent":80}}}`)},
		"setting": &stored[setting]{meta: m, model: setting{Identifier: "units", Value: map[string]any{"z": 1, "a": []any{1.5, "x"}}, Type: "json"}},
		"empty":   &stored[setting]{},
		"general setting": &stored[json.RawMessage]{meta: m, model: json.RawMessage("{\"a\":1.50,\"c\":1e21,\"d\":1e-7," +
			"\"e\":0.000001,\"f\":12345678901234567,\"h\":\"<\u2028>\",\"i\":1E2,\"k\":\"\\u0041\",\"Z\":0,\"value\":[2.50]}")},
		"general setting with non-ASCII names": &stored[json.RawMessage]{meta: m,
			model: json.RawMessage("{\"\u00e9\":1,\"\u03a9\":2,\"\u2028\":\"\u00e9\",\"z\":true}")},
	}
}

// An entry's model declares its fields in the order of their JSON names, so that they are written without being sorted
// (sortFields)
func TestEntryFieldsAreInOrder(t *testing.T) {
	names := []string{}
	for field := range reflect.TypeFor[nightscoutmodels.Entry]().Fields() {
		if name, _, _ := strings.Cut(field.Tag.Get("json"), ","); name != "-" {
			names = append(names, name)
		}
	}
	require.True(t, slices.IsSorted(names), "%v", names)
}

// A search's response is its documents' JSON as an encoder writes them: an array on API v1, and its result on API v3,
// an empty one when there are none
func TestWriteRecordsIsItsDocumentsJSON(t *testing.T) {
	documents := []nsutils.Document{fieldsDocument{id: "bg", fields: map[string]any{"enteredBy": "Tom & <Jerry> ", "glucose": 5.0}}}
	for _, document := range testDocuments(t) {
		documents = append(documents, document)
	}
	for _, records := range [][]nsutils.Document{nil, documents, dayOfEntries()} {
		v1, v3 := []json.RawMessage{}, []json.RawMessage{}
		for _, record := range records {
			v1 = append(v1, record.JSON(false, nil))
			v3 = append(v3, record.JSON(true, nil))
		}
		response := httptest.NewRecorder()
		nsutils.WriteRecordsV1(response, records, nil)
		require.Equal(t, written(t, v1), response.Body.String())
		require.Equal(t, "application/json", response.Header().Get("Content-Type"))
		response = httptest.NewRecorder()
		nsutils.WriteRecordsV3(response, records, nil)
		require.Equal(t, written(t, map[string]any{"status": 200, "result": v3}), response.Body.String())
		require.Equal(t, 200, response.Code)
	}
}

// A document is written from its model's JSON with the fields, and values, it had when it was read back as a map
// first, in either API version and with or without fields asked for: the server's over the model's, units labelled
// as the settings write them, and HTML, nested objects and numbers as they were
func TestDocumentJSONIsItsFields(t *testing.T) {
	for name, document := range testDocuments(t) {
		for _, v3 := range []bool{false, true} {
			for _, only := range [][]string{nil, {"_id", "identifier", "units", "notes", "date", "openaps", "value", "missing"}} {
				var want map[string]any
				switch s := document.(type) {
				case *stored[nightscoutmodels.Entry]:
					want = mapFields(*s, v3, only)
				case *stored[nightscoutmodels.Treatment]:
					want = mapFields(*s, v3, only)
				case *stored[nightscoutmodels.DeviceStatus]:
					want = mapFields(*s, v3, only)
				case *stored[setting]:
					want = mapFields(*s, v3, only)
				case *stored[json.RawMessage]:
					want = mapFields(*s, v3, only)
				}
				require.Equal(t, written(t, want), written(t, document.JSON(v3, only)), "%s v3=%v fields=%v", name, v3, only)
				if only == nil {
					require.Equal(t, written(t, want), written(t, document.Fields(v3)), "%s v3=%v", name, v3)
				}
			}
		}
	}
}

// A document is written as Canonicalize writes it, as it was when the whole object was read again to write it, with
// -0 as 0 and its non-ASCII names and nested objects in order
func TestDocumentJSONIsCanonical(t *testing.T) {
	documents := testDocuments(t)
	documents["negative zero"] = &stored[json.RawMessage]{model: json.RawMessage(`{"b":-0,"j":-0.0,"n":{"y":-0,"x":1.0}}`)}
	for name, document := range documents {
		for _, v3 := range []bool{false, true} {
			written := document.JSON(v3, nil)
			canonical := jsontext.Value(slices.Clone(written))
			require.NoError(t, canonical.Canonicalize(jsontext.EscapeForJS(true)))
			require.Equal(t, string(canonical), string(written), "%s v3=%v", name, v3)
		}
	}
}

// A value is written as it is, and not through Canonicalize, only when Canonicalize would leave it as it is: alone, in
// an array and as an object's value. Arrays and objects with their names in order, as most of a device status is kept,
// are such values. One with a space, names out of order or twice, or a number or string written another way is not.
func TestCanonicalIsOnlyWhatCanonicalizeLeaves(t *testing.T) {
	already := []string{`{}`, `[]`, `[[]]`, `{"a":{}}`, `{"a":1,"b":[1,2.5,"x",true,false,null],"c":{"d":"e"}}`,
		`[0.000001,-1.5,123456789012345]`, `{"":1,"a":2}`, `"a,b}]"`, `{"a":"x,y","b":"}"}`, `{"a":1,"a ":2,"a!":3,"ab":4}`,
		`{"A":1,"a":2}`, `{"iob":{"iob":1.0870623804830117,"timestamp":"2026-01-01T00:00:00Z"},"predicted":{"values":[114,115.88]}}`}
	not := []string{`{"b":1,"a":2}`, `{"a":1,"a":2}`, `{"a": 1}`, `{"a" :1}`, `[1, 2]`, `[1 ,2]`, `[ ]`, `{ }`, `[1.0]`, `[1e2]`, `[-0]`,
		`{"a":"\u0041"}`, `{"\u0061":1}`, `["é"]`, `{"é":1}`, `[1e21]`, `[0.0000001]`, `[12345678901234567]`, "[1\n]", " [1]", "[1] ",
		`{"a":{"c":1,"b":2}}`, `[{"b":1,"a":2}]`, `{"a":1,"A":2}`, `{"a ":1,"a":2}`, `{"a!":1,"a":2}`, `{"ab":1,"a":2}`, `["a\"b"]`}
	leaves := func(value string) bool {
		written := jsontext.Value(value)
		return written.Canonicalize(jsontext.EscapeForJS(true)) == nil && string(written) == value
	}
	for _, value := range already {
		require.True(t, canonical([]byte(value)), value)
	}
	for _, value := range not {
		require.False(t, canonical([]byte(value)), value)
	}
	values := slices.Concat(already, not)
	for _, a := range values {
		for _, b := range values {
			for _, value := range []string{a, "[" + a + "," + b + "]", `{"a":` + a + `,"b":` + b + `}`, `{"b":` + a + `,"a":` + b + `}`, `{"a":[` + a + `],"c":{"d":` + b + `}}`} {
				if canonical([]byte(value)) {
					require.True(t, leaves(value), value)
				}
			}
		}
	}
	for _, a := range already {
		for _, b := range already {
			require.True(t, canonical([]byte(`{"a":[`+a+`],"c":{"d":`+b+`}}`)), "%s %s", a, b)
		}
	}
}

// A Loop's device status as it is written in a search, whose loop, uploader and override objects are kept canonical
// Run with go test -run XXX -bench DeviceStatusJSON -benchmem ./server/nightscoutapi/nscollections
func BenchmarkDeviceStatusJSON(b *testing.B) {
	document := stored[nightscoutmodels.DeviceStatus]{meta: meta{id: "0123456789abcdef01234567", occurredAt: 1_700_000_000_000},
		model: model[nightscoutmodels.DeviceStatus](b, `{"device":"loop://iPhone","loop":{"automaticDoseRecommendation":{"bolusVolume":0.05,`+
			`"tempBasalAdjustment":{"duration":30,"rate":0.65},"timestamp":"2023-11-14T22:13:20Z"},"cob":{"cob":5.0947962907626785,`+
			`"timestamp":"2023-11-14T22:13:20Z"},"enacted":{"bolusVolume":0.05,"duration":30,"rate":0.65,"received":true,`+
			`"timestamp":"2023-11-14T22:13:20Z"},"iob":{"iob":1.0870623804830117,"timestamp":"2023-11-14T22:13:20Z"},"name":"Loop",`+
			`"predicted":{"startDate":"2023-11-14T22:13:20Z","values":[114,115.88,120.29,123.05,123.98,123.57,122.9,121.95,120.71,119.17,`+
			`117.34,115.4,114,115.88,120.29,123.05,123.98,123.57,122.9,121.95,120.71,119.17,117.34,115.4]},"recommendedBolus":0.15,`+
			`"timestamp":"2023-11-14T22:13:20Z","version":"3.6.0"},"override":{"active":true,"currentCorrectionRange":{"maxValue":160,`+
			`"minValue":140},"duration":2700,"multiplier":0.8,"name":"Running","timestamp":"2023-11-14T22:13:20Z"}}`)}
	require.True(b, canonical(*document.model.LoopRaw))
	var out []byte
	b.ReportAllocs()
	for b.Loop() {
		out = document.AppendJSON(out[:0], false, nil)
	}
}
