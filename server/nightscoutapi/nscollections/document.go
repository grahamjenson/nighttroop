package nscollections

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/types"
)

// stored is a collection's Nightscout model, with the server's fields from its row. It is only made into JSON fields
// when it is written.
type stored[NS any] struct {
	meta
	model NS
	// unitsLabels are how the identity's settings write units, by Nighttroop's, when they differ
	unitsLabels map[string]string
}

// meta are the fields the server keeps for every document
type meta struct {
	id                      string
	srvCreated, srvModified int64
	occurredAt, utcOffset   int64
	subject                 string
	deletedAt               *int64
}

func (m meta) Identifier() string { return m.id }
func (m meta) Modified() int64    { return m.srvModified }
func (m meta) OccurredAt() int64  { return m.occurredAt }

// row is a database model as a document's server fields, read as the model it is, so that it is not allocated again
func row[DM SharedDBFields](model *DM) meta {
	dbModel := *model
	m := meta{id: dbModel.GetID(), srvCreated: dbModel.GetCreatedAt(), srvModified: dbModel.GetUpdatedAt(),
		occurredAt: dbModel.GetOccurredAt(), subject: dbModel.GetCreatedByIdentityName(), deletedAt: dbModel.GetDeletedAt()}
	if offset := dbModel.GetUtcOffsetMinutes(); offset != nil {
		m.utcOffset = *offset
	}
	return m
}

// Fields is it as JSON fields, each value as JSON reads it
func (s *stored[NS]) Fields(v3 bool) map[string]any {
	out := map[string]any{}
	_ = json.Unmarshal(s.JSON(v3, nil), &out)
	return out
}

// field is a JSON object's field, with its value as JSON
type field struct {
	name  string
	value []byte
}

// JSON is it as a JSON object of its fields, or of only the given fields less _id when there are any
func (s *stored[NS]) JSON(v3 bool, only []string) json.RawMessage {
	return s.AppendJSON(nil, v3, only)
}

// reader is a decoder of a document's model's JSON, and the buffer it reads, with the encoder that writes that JSON
// and the buffer it writes to
type reader struct {
	decoder jsontext.Decoder
	input   bytes.Buffer
	encoder jsontext.Encoder
	output  bytes.Buffer
}

// marshal is the model's JSON as json.Marshal writes it, or nil when it cannot be, written to the reader's buffer so
// that it is not allocated for each document: it is read only until the reader is put back
func (r *reader) marshal(model any) []byte {
	r.output.Reset()
	r.encoder.Reset(&r.output, json.DefaultOptionsV1())
	if jsonv2.MarshalEncode(&r.encoder, model) != nil {
		return nil
	}
	return bytes.TrimSuffix(r.output.Bytes(), []byte{'\n'})
}

// readers read the documents' models' JSON, one kept for the next document, as a search writes many
var readers = sync.Pool{New: func() any { return new(reader) }}

// AppendJSON appends its JSON to dst. As a search writes many, the model's fields are copied from its JSON rather than
// read back into values, and the object is then written as its fields read back would be: names in order, numbers as
// JSON reads them, strings as the API escapes them. Only the values not already written in that form are read again. It
// is a document's own, not a copy's, so that the model is marshalled where it is and not copied to the heap.
func (s *stored[NS]) AppendJSON(dst []byte, v3 bool, only []string) []byte {
	var model any = &s.model
	if forV3, ok := model.(interface{ V3() any }); ok && v3 {
		model = forV3.V3()
	}
	// A model with its own MarshalJSON is marshalled from its value, so its JSON is not copied and checked again
	if value, ok := model.(interface{ JSONValue() any }); ok {
		model = value.JSONValue()
	}
	read := readers.Get().(*reader)
	defer readers.Put(read)
	raw := read.marshal(model)
	// The fields are kept on the stack, to be written once they are sorted
	var room [32]field
	var serverRoom [16]field
	server, without := s.server(v3, serverRoom[:0])
	fields := room[:0]
	add := func(name string, value []byte) {
		if name != without && (len(only) == 0 || (name != "_id" && slices.Contains(only, name))) {
			fields = append(fields, field{name, value})
		}
	}
	// The names are cut from one copy of the model's JSON, so that each is not copied. The decoder reads the JSON
	// from the buffer kept with the decoder, so that neither is allocated.
	text := string(raw)
	read.input = *bytes.NewBuffer(raw)
	decoder := &read.decoder
	decoder.Reset(&read.input, jsontext.AllowDuplicateNames(true))
	if token, err := decoder.ReadToken(); err == nil && token.Kind() == '{' {
		for decoder.PeekKind() == '"' {
			quoted, _ := decoder.ReadValue()
			name := text[int(decoder.InputOffset())-len(quoted)+1 : decoder.InputOffset()-1]
			if bytes.IndexByte(quoted, '\\') >= 0 {
				unquoted, _ := jsontext.AppendUnquote(nil, quoted)
				name = string(unquoted)
			}
			// The value as it is in the model's JSON, which the decoder's own is only until it reads on
			decoded, _ := decoder.ReadValue()
			value := raw[int(decoder.InputOffset())-len(decoded) : decoder.InputOffset()]
			if name == "units" && len(s.unitsLabels) > 0 {
				var label string
				if value[0] == '"' && bytes.IndexByte(value, '\\') < 0 {
					// A string with no escapes is its own text, so it is not read as JSON
					label = s.unitsLabels[string(value[1:len(value)-1])]
				} else if units := ""; json.Unmarshal(value, &units) == nil {
					label = s.unitsLabels[units]
				}
				if label != "" {
					value = quotedLabel(label)
				}
			}
			if name == "store" && len(s.unitsLabels) > 0 {
				value = storeUnits(value, s.unitsLabels)
			}
			if !slices.ContainsFunc(server, func(f field) bool { return f.name == name }) {
				add(name, value)
			}
		}
	}
	fromModel := len(fields)
	for _, f := range server {
		add(f.name, f.value)
	}
	// Names in the order Canonicalize sorts them, which is the order of their bytes when they are all ASCII
	ascii := !slices.ContainsFunc(fields, func(f field) bool {
		return strings.ContainsFunc(f.name, func(r rune) bool { return r >= utf8.RuneSelf })
	})
	sortFields(fields, fromModel)
	out := append(slices.Grow(dst, len(raw)+256), '{')
	for i, f := range fields {
		if i > 0 {
			out = append(out, ',')
		}
		out, _ = jsontext.AppendQuote(out, f.name)
		out = append(out, ':')
		if !ascii || canonical(f.value) {
			out = append(out, f.value...)
			continue
		}
		value := jsontext.Value(slices.Clone(f.value))
		_ = value.Canonicalize(jsontext.EscapeForJS(true))
		out = append(out, value...)
	}
	out = append(out, '}')
	if !ascii {
		written := jsontext.Value(slices.Clone(out[len(dst):]))
		_ = written.Canonicalize(jsontext.EscapeForJS(true))
		out = append(out[:len(dst)], written...)
	}
	return out
}

// canonical is whether a value is already as Canonicalize writes it: a literal, an ASCII string with no escapes, a
// whole number short enough to be exact as a float64, a number as its float64 is written in fixed notation, or an
// array or object of such values with no space between them, an object's names in their order. Most of a device status
// is objects kept as they were last written, so they are checked, which reads them once, and not written again.
func canonical(value []byte) bool {
	return canonicalEnd(value) == len(value)
}

// canonicalEnd is where the canonical value that data starts with ends, or -1 when it does not start with one
func canonicalEnd(data []byte) int {
	if len(data) == 0 {
		return -1
	}
	closing := byte(']')
	switch data[0] {
	case '"':
		end := 1 + bytes.IndexByte(data[1:], '"')
		if end == 0 || slices.ContainsFunc(data[:end], func(c byte) bool { return c == '\\' || c >= utf8.RuneSelf }) {
			return -1
		}
		return end + 1
	case '{':
		closing = '}'
	case '[':
	default:
		end := bytes.IndexAny(data, ",]}")
		if end < 0 {
			end = len(data)
		}
		if !canonicalScalar(data[:end]) {
			return -1
		}
		return end
	}
	if len(data) > 1 && data[1] == closing {
		return 2
	}
	var last []byte
	for at := 1; at < len(data); at++ {
		if closing == '}' {
			// A name is a string after the name before it, with no name twice, then its colon
			end := canonicalEnd(data[at:])
			if end < 0 || data[at] != '"' || at+end >= len(data) || data[at+end] != ':' || (last != nil && bytes.Compare(last, data[at+1:at+end-1]) >= 0) {
				return -1
			}
			last, at = data[at+1:at+end-1:at+end-1], at+end+1
		}
		end := canonicalEnd(data[at:])
		if at += end; end < 0 || at >= len(data) {
			return -1
		} else if data[at] == closing {
			return at + 1
		} else if data[at] != ',' {
			return -1
		}
	}
	return -1
}

// sortFields sorts the fields by name. The model's, the first fromModel of them, are already sorted when its struct
// declares them in that order, as Entry does: then each of the server's is only put in its place among them.
func sortFields(fields []field, fromModel int) {
	for i := 1; i < fromModel; i++ {
		if fields[i-1].name >= fields[i].name {
			slices.SortFunc(fields, func(a, b field) int { return strings.Compare(a.name, b.name) })
			return
		}
	}
	for i := fromModel; i < len(fields); i++ {
		f, at := fields[i], i
		for ; at > 0 && fields[at-1].name > f.name; at-- {
			fields[at] = fields[at-1]
		}
		fields[at] = f
	}
}

// canonicalScalar is whether a literal or a number is as Canonicalize writes it
func canonicalScalar(value []byte) bool {
	switch string(value) {
	case "true", "false", "null":
		return true
	case "", "-0":
		return false
	}
	if len(value) <= 15 && !slices.ContainsFunc(value, func(c byte) bool { return (c < '0' || c > '9') && c != '-' }) {
		return true
	}
	number, err := strconv.ParseFloat(string(value), 64)
	var formatted [32]byte
	return err == nil && (string(value) == "0" || math.Abs(number) >= 1e-6 && math.Abs(number) < 1e21) &&
		bytes.Equal(strconv.AppendFloat(formatted[:0], number, 'f', -1, 64), value)
}

// server appends to fields the server's fields, over the model's, and is them and the one of _id and identifier the
// API version does not have. Every document is written with a created_at, and a date on API v3, and with its
// collection's time aliases written on the API version.
func (s *stored[NS]) server(v3 bool, fields []field) ([]field, string) {
	// The values are cut from one buffer, so that each is not allocated. Each alias writes the same time, as
	// toISOString writes it or in milliseconds, so it is formatted once for all of them.
	buf := append(make([]byte, 0, 128+len(s.id)+len(s.subject)), '"')
	buf = append(time.UnixMilli(s.occurredAt).UTC().AppendFormat(buf, types.ISOLayout), '"')
	iso := buf[:len(buf):len(buf)]
	buf = strconv.AppendInt(buf, s.occurredAt, 10)
	millis := buf[len(iso):len(buf):len(buf)]
	written := func(alias types.TimeAlias) {
		if alias.Writes(v3) && !slices.ContainsFunc(fields, func(f field) bool { return f.name == alias.Name }) {
			value := iso
			if alias.Millis {
				value = millis
			}
			fields = append(fields, field{alias.Name, value})
		}
	}
	written(types.TimeAlias{Name: "created_at"})
	if v3 {
		written(types.TimeAlias{Name: "date", Millis: true})
	}
	if timed, ok := any(&s.model).(interface{ TimeAliases() types.TimeAliases }); ok {
		for _, alias := range timed.TimeAliases() {
			written(alias)
		}
	}
	// add is a field of what was appended to the buffer
	add := func(name string, appended []byte) {
		fields = append(fields, field{name, appended[len(buf):len(appended):len(appended)]})
		buf = appended
	}
	quoted := func(name, value string) {
		appended, _ := jsontext.AppendQuote(buf, value)
		add(name, appended)
	}
	add("utcOffset", strconv.AppendInt(buf, s.utcOffset, 10))
	if !v3 {
		quoted("_id", s.id)
		return fields, "identifier"
	}
	quoted("identifier", s.id)
	add("srvCreated", strconv.AppendInt(buf, s.srvCreated, 10))
	add("srvModified", strconv.AppendInt(buf, s.srvModified, 10))
	quoted("subject", s.subject)
	add("isValid", strconv.AppendBool(buf, s.deletedAt == nil))
	add("isReadOnly", append(buf, "false"...))
	return fields, "_id"
}

// quote is a string as JSON
func quote(s string) []byte {
	out, _ := jsontext.AppendQuote(nil, s)
	return out
}

// nightscoutUnits are how Nightscout writes each units, by Nighttroop's, as apps read only their own spelling: AAPS
// knows only mg/dl and mmol, and xDrip4iOS reads a BG check's glucose as mg/dL only when its units are exactly mg/dl, so
// it saw 110 come back as 1982 and uploaded it again every 15 seconds
var nightscoutUnits = map[string]string{string(consts.UnitsMGDL): "mg/dl", string(consts.UnitsMMOLL): "mmol"}

// quotedUnits are Nightscout's units labels as JSON, quoted once and not for each document a search writes. Nothing
// writes to them, as a document's values are only copied.
var quotedUnits = func() map[string][]byte {
	quoted := map[string][]byte{}
	for _, label := range nightscoutUnits {
		quoted[label] = quote(label)
	}
	return quoted
}()

// quotedLabel is a units label as JSON
func quotedLabel(label string) []byte {
	if quoted, ok := quotedUnits[label]; ok {
		return quoted
	}
	return quote(label)
}

// storeUnits is a profile store with the units of each of its profiles spelt by labels, as the document's own units
// are: AAPS and T1D Carer read a profile's own units, and read every spelling but mmol as mg/dL, so a profile in mmol/L
// had targets of 5 mg/dL. A store that is not profiles by name is as it was.
func storeUnits(store []byte, labels map[string]string) []byte {
	var profiles map[string]map[string]json.RawMessage
	if json.Unmarshal(store, &profiles) != nil {
		return store
	}
	changed := false
	for _, profile := range profiles {
		units := ""
		if json.Unmarshal(profile["units"], &units) == nil && labels[units] != "" {
			profile["units"], changed = quote(labels[units]), true
		}
	}
	if spelt, err := json.Marshal(profiles); changed && err == nil {
		return spelt
	}
	return store
}

// unitsLabels are how the Nightscout API writes each units for the identity's device, where it is not as Nighttroop
// writes them: Nightscout's spelling for every device but Loop, which reads only Nighttroop's, mg/dL and mmol/L
func unitsLabels(siteContext *httputils.SiteContext) map[string]string {
	if siteContext == nil {
		return nil
	}
	if identity := siteContext.IdentityModel; identity != nil && identity.Client != nil && *identity.Client == "loop" {
		return nil
	}
	return nightscoutUnits
}
