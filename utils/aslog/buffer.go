package aslog

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// TestOutput is where a test server writes its logs: stdout, unless the tests keep them to show with a failing test
var TestOutput io.Writer = os.Stdout

// Record is a log held to be written to the logs DB, with its site, request, job and identity taken out of its
// attributes
type Record struct {
	Time       time.Time
	Level      string
	Message    string
	Attributes string
	SiteID     string
	RequestID  string
	JobID      string
	Who
}

// Who is the identity a record was for: the site's (IdentityID) or a control admin (ControlIdentityID), and its name
type Who struct {
	IdentityID, ControlIdentityID *int64
	IdentityName                  string
}

// The most of a record kept, and of all records held at once: the logs DB's writes keep up with far less, so more is
// only a write that is slow or failing, which must not grow the server's memory
const (
	maxMessageBytes    = 512
	maxAttributesBytes = 2048
	maxBufferedBytes   = 1 << 20
	// FlushRecords is how many records are written to the logs DB at once
	FlushRecords = 1000
)

// Buffer holds the records logged since they were last taken. Past maxBufferedBytes new records are only counted.
type Buffer struct {
	mu      sync.Mutex
	records []Record
	bytes   int
	dropped int
	// Full is signalled when FlushRecords records are held, so they are written without waiting for the next tick
	Full chan struct{}
}

// Logs is the server's buffer, which every slog log is copied into for the logs DB to write
var Logs = &Buffer{Full: make(chan struct{}, 1)}

func (b *Buffer) add(record Record) {
	b.mu.Lock()
	defer b.mu.Unlock()
	size := record.size()
	if b.bytes+size > maxBufferedBytes {
		b.dropped++
		return
	}
	b.records, b.bytes = append(b.records, record), b.bytes+size
	if len(b.records) == FlushRecords {
		select {
		case b.Full <- struct{}{}:
		default:
		}
	}
}

// Take is up to FlushRecords of the oldest records held, and how many were dropped since the last take
func (b *Buffer) Take() ([]Record, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := min(len(b.records), FlushRecords)
	taken := append([]Record(nil), b.records[:n]...)
	b.records = append(b.records[:0], b.records[n:]...)
	for _, record := range taken {
		b.bytes -= record.size()
	}
	dropped := b.dropped
	b.dropped = 0
	return taken, dropped
}

// size is about what a record holds in memory, its text
func (r Record) size() int {
	return len(r.Message) + len(r.Attributes) + len(r.SiteID) + len(r.RequestID) + len(r.JobID)
}

// BufferHandler copies each log into a Buffer, beside the handlers writing it to standard out. Nothing here logs
// under a group, so a group's attributes are kept beside the others.
type BufferHandler struct {
	Buffer *Buffer
	attrs  []slog.Attr
}

// Enabled is info and above, so the logs DB keeps no debug logs, which only standard out has
func (h BufferHandler) Enabled(_ context.Context, l slog.Level) bool { return l >= slog.LevelInfo }

func (h BufferHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	h.attrs = append(append([]slog.Attr(nil), h.attrs...), attrs...)
	return h
}

func (h BufferHandler) WithGroup(string) slog.Handler { return h }

func (h BufferHandler) Handle(_ context.Context, r slog.Record) error {
	record := Record{Time: r.Time, Level: level(r.Level), Message: truncate(r.Message, maxMessageBytes)}
	attributes := make([]slog.Attr, 0, len(h.attrs)+r.NumAttrs())
	add := func(attr slog.Attr) bool {
		if !record.setID(attr) && attr.Key != "ip" {
			attributes = append(attributes, attr)
		}
		return true
	}
	for _, attr := range h.attrs {
		add(attr)
	}
	r.Attrs(add)
	if len(attributes) > 0 {
		raw, err := appendObject(make([]byte, 0, 512), attributes)
		if err != nil || len(raw) > maxAttributesBytes {
			raw = []byte(`{"truncated":true}`)
		}
		record.Attributes = string(raw)
	}
	h.Buffer.add(record)
	return nil
}

// setID sets the record's site, request, job or identity from an attribute of that key, saying whether it was one
func (r *Record) setID(attr slog.Attr) bool {
	id := func() *int64 {
		if attr.Value.Kind() != slog.KindInt64 {
			return nil
		}
		return new(attr.Value.Int64())
	}
	switch attr.Key {
	case "identity_id":
		r.IdentityID = id()
	case "control_identity_id":
		r.ControlIdentityID = id()
	case "identity_name":
		r.IdentityName = truncate(attr.Value.String(), 64)
	case "site_id":
		r.SiteID = truncate(attr.Value.String(), 32)
	case "request_id":
		r.RequestID = truncate(attr.Value.String(), 64)
	case "job_id":
		r.JobID = truncate(attr.Value.String(), 32)
	default:
		return false
	}
	return true
}

// appendObject writes attrs to buf as a JSON object, as json.Marshal writes a map of them, without making the map: its
// keys in order, a key logged again with its last value, and no IP address, which the logs DB does not keep. It puts
// attrs in order.
func appendObject(buf []byte, attrs []slog.Attr) ([]byte, error) {
	slices.SortStableFunc(attrs, func(a, b slog.Attr) int { return strings.Compare(a.Key, b.Key) })
	buf = append(buf, '{')
	for i, attr := range attrs {
		if attr.Key == "ip" || i+1 < len(attrs) && attrs[i+1].Key == attr.Key {
			continue
		}
		if buf[len(buf)-1] != '{' {
			buf = append(buf, ',')
		}
		var err error
		if buf, err = appendValue(append(appendString(buf, attr.Key), ':'), attr.Value); err != nil {
			return nil, err
		}
	}
	return append(buf, '}'), nil
}

// appendValue writes an attribute's value to buf as JSON, a group as an object and an error as what it says
func appendValue(buf []byte, v slog.Value) ([]byte, error) {
	v = v.Resolve()
	switch v.Kind() {
	case slog.KindGroup:
		// A copy is put in order, as the log's other handlers read the group too
		return appendObject(buf, slices.Clone(v.Group()))
	case slog.KindString:
		return appendString(buf, v.String()), nil
	case slog.KindInt64:
		return strconv.AppendInt(buf, v.Int64(), 10), nil
	case slog.KindDuration:
		return strconv.AppendInt(buf, int64(v.Duration()), 10), nil
	case slog.KindBool:
		return strconv.AppendBool(buf, v.Bool()), nil
	case slog.KindTime:
		buf, err := v.Time().AppendText(append(buf, '"'))
		return append(buf, '"'), err
	}
	value := v.Any()
	if err, ok := value.(error); ok {
		value = err.Error()
	}
	raw, err := json.Marshal(value)
	return append(buf, raw...), err
}

// appendString writes s to buf as json.Marshal does. Most of what is logged has nothing to escape, and is written as
// it is.
func appendString(buf []byte, s string) []byte {
	for i := range len(s) {
		if c := s[i]; c < ' ' || c > '~' || c == '"' || c == '\\' || c == '<' || c == '>' || c == '&' {
			quoted, _ := json.Marshal(s)
			return append(buf, quoted...)
		}
	}
	return append(append(append(buf, '"'), s...), '"')
}

// level is the logs table's level for a slog level, rounding one between them down
func level(l slog.Level) string {
	switch {
	case l >= slog.LevelError:
		return "error"
	case l >= slog.LevelWarn:
		return "warn"
	case l >= slog.LevelInfo:
		return "info"
	}
	return "debug"
}

// truncate keeps s within n bytes, cutting it at a whole character
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n-3], "") + "..."
}

// IDs are the request and background job run ctx logs, "" for none
func IDs(ctx context.Context) (requestID, jobID string) {
	record := Of(ctx)
	return record.RequestID, record.JobID
}

// Of is a record with the site, request, job and identity ctx logs, and nothing else
func Of(ctx context.Context) Record {
	var record Record
	for _, attr := range attrsOf(ctx) {
		record.setID(attr)
	}
	return record
}
