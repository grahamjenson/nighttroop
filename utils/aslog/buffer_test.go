package aslog

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A log is held with its site, request and job taken from its context, and the rest of its attributes as JSON, its
// groups as objects, less any IP address
func TestBufferHandlerHoldsLogsWithTheirIDs(t *testing.T) {
	buffer := &Buffer{Full: make(chan struct{}, 1)}
	logger := slog.New(ContextHandler{BufferHandler{Buffer: buffer}})
	ctx := NewJob(NewContext(context.Background(), slog.String("request_id", "req-1"), slog.String("site_id", "abcdefgh")), "sync")

	logger.With("component", "sync").WarnContext(ctx, "skipped", "count", 3, "error", errors.New("refused"),
		slog.Group("request", slog.String("path", "/api"), slog.String("ip", "10.0.0.1")), slog.String("ip", "10.0.0.2"))
	records, dropped := buffer.Take()
	require.Zero(t, dropped)
	require.Len(t, records, 1)
	record := records[0]
	require.Equal(t, "warn", record.Level)
	require.Equal(t, "skipped", record.Message)
	require.Equal(t, "abcdefgh", record.SiteID)
	require.Equal(t, "req-1", record.RequestID)
	require.Len(t, record.JobID, 16)
	require.JSONEq(t, `{"component":"sync","count":3,"error":"refused","job":"sync","request":{"path":"/api"}}`, record.Attributes)
}

// A record is cut short, and past the buffer's limit logs are dropped and counted rather than held, so a slow or
// failing write never grows memory
func TestBufferKeepsWithinItsLimits(t *testing.T) {
	buffer := &Buffer{Full: make(chan struct{}, 1)}
	logger := slog.New(BufferHandler{Buffer: buffer})

	logger.Info(strings.Repeat("m", 5000), "big", strings.Repeat("a", 5000))
	records, _ := buffer.Take()
	require.LessOrEqual(t, len(records[0].Message), maxMessageBytes)
	require.Equal(t, `{"truncated":true}`, records[0].Attributes)

	for range 3000 {
		logger.Info(strings.Repeat("m", 500))
	}
	require.Len(t, buffer.Full, 1, "a full batch is signalled to be written")
	taken, dropped := buffer.Take()
	require.Len(t, taken, FlushRecords)
	require.Positive(t, dropped)
	require.LessOrEqual(t, 500*(len(taken)+len(buffer.records)), maxBufferedBytes)
}

// Logs at info and above are held for the logs DB; debug logs are only written to standard out
func TestBufferHandlerLeavesOutDebug(t *testing.T) {
	buffer := &Buffer{Full: make(chan struct{}, 1)}
	logger := slog.New(ContextHandler{BufferHandler{Buffer: buffer}})
	logger.Debug("debug")
	logger.Info("info")
	logger.Warn("warn")
	logger.Error("error")
	records, _ := buffer.Take()
	levels := []string{}
	for _, record := range records {
		levels = append(levels, record.Level)
	}
	require.Equal(t, []string{"info", "warn", "error"}, levels)
}

// mapOf is attrs as the map the handler once made of them, which json.Marshal writes as the handler now does itself
func mapOf(attrs []slog.Attr) map[string]any {
	object := map[string]any{}
	for _, attr := range attrs {
		value := attr.Value.Resolve()
		switch err, isError := value.Any().(error); {
		case attr.Key == "ip":
		case value.Kind() == slog.KindGroup:
			object[attr.Key] = mapOf(value.Group())
		case isError:
			object[attr.Key] = err.Error()
		default:
			object[attr.Key] = value.Any()
		}
	}
	return object
}

type valuer struct{}

func (valuer) LogValue() slog.Value { return slog.GroupValue(slog.String("b", "2"), slog.Int("a", 1)) }

// A log's attributes are held as the JSON of a map of them, byte for byte: keys in order, a key logged again with its
// last value, text escaped, and each kind of value as JSON writes it. The log's own attributes stay in their order,
// as its other handlers read them too.
func TestBufferHandlerWritesAttributesAsAMapsJSON(t *testing.T) {
	buffer := &Buffer{Full: make(chan struct{}, 1)}
	logger := slog.New(BufferHandler{Buffer: buffer})
	now := time.Date(2026, 11, 29, 22, 30, 1, 123456789, time.FixedZone("NZDT", 13*3600))
	header := []slog.Attr{slog.Any("User-Agent", []string{"Loop <3>"}), slog.Any("Accept", []string{"*/*"})}
	attrs := []slog.Attr{
		slog.String("z", "last"), slog.String("a", "first"), slog.String("a", "again"), slog.String("", "no key"),
		slog.String("escaped", "a \"quote\" \\ <b> & é \n   \xff \x7f"), slog.String("kéy <", "value"),
		slog.Int("int", -3), slog.Uint64("uint", 1<<63), slog.Float64("float", 1e21), slog.Float64("small", 0.000001234),
		slog.Bool("bool", true), slog.Duration("latency", 1500*time.Microsecond), slog.Time("time", now),
		slog.Time("utc", now.UTC()), slog.Time("zero", time.Time{}), slog.Any("error", errors.New("refused <")),
		slog.Any("nil", nil), slog.Any("params", map[string]string{"b": "2", "a": "1"}), slog.Any("valuer", valuer{}),
		slog.Group("request", slog.String("path", "/api"), slog.String("ip", "10.0.0.1"), slog.String("path", "/again"),
			slog.Attr{Key: "header", Value: slog.GroupValue(header...)}, slog.Attr{Key: "none", Value: slog.GroupValue()}),
	}
	want, err := json.Marshal(mapOf(attrs))
	require.NoError(t, err)
	logger.LogAttrs(t.Context(), slog.LevelInfo, "all kinds", attrs...)
	records, _ := buffer.Take()
	require.Equal(t, string(want), records[0].Attributes)
	require.Equal(t, "User-Agent", header[0].Key, "the log's own attributes are not put in order")

	// What JSON cannot write is not held, as before
	for _, attr := range []slog.Attr{slog.Float64("nan", math.NaN()), slog.Time("far", time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)),
		slog.Group("request", slog.Any("func", func() {}))} {
		_, err := json.Marshal(mapOf([]slog.Attr{attr}))
		require.Error(t, err, attr.Key)
		logger.LogAttrs(t.Context(), slog.LevelInfo, "not JSON", slog.String("a", "kept"), attr)
		records, _ = buffer.Take()
		require.Equal(t, `{"truncated":true}`, records[0].Attributes, attr.Key)
	}

	// Only an IP address, or nothing, is no attributes
	logger.LogAttrs(t.Context(), slog.LevelInfo, "no attributes", slog.String("ip", "10.0.0.2"), slog.String("site_id", "abcdefgh"))
	records, _ = buffer.Take()
	require.Empty(t, records[0].Attributes)
}

// BenchmarkBufferHandlerRequestLog is a request's log held for the logs DB, as each request to the server logs one.
// Run with go test -run XXX -bench BufferHandlerRequestLog -benchmem ./utils/aslog
func BenchmarkBufferHandlerRequestLog(b *testing.B) {
	buffer := &Buffer{Full: make(chan struct{}, 1)}
	handler := BufferHandler{Buffer: buffer}.WithAttrs([]slog.Attr{slog.String("site_id", "abcdefgh"),
		slog.String("request_id", "host/abc123-000001"), slog.Int("identity_id", 2), slog.String("identity_name", "phone")})
	now := time.Now().UTC()
	record := slog.NewRecord(now, slog.LevelInfo, "200: OK", 0)
	record.AddAttrs(
		slog.Group("request", slog.Time("time", now), slog.String("method", "GET"), slog.String("host", "abcdefgh.ns.example.com"),
			slog.String("path", "/api/v1/entries.json"), slog.String("query", "count=1"), slog.Any("params", map[string]string{}),
			slog.String("route", "/api/v1/entries.json"), slog.String("referer", ""), slog.String("ip", "10.0.0.1:1234"),
			slog.Int("length", 0), slog.String("user-agent", "Loop/3.4 (iPhone; iOS 18.0)")),
		slog.Group("response", slog.Time("time", now), slog.Duration("latency", 150*time.Microsecond), slog.Int("status", 200), slog.Int("length", 312)))
	b.ReportAllocs()
	for b.Loop() {
		_ = handler.Handle(b.Context(), record)
		buffer.Take()
	}
}
