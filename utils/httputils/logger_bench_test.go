package httputils

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	slogmulti "github.com/samber/slog-multi"
	"nighttroop.t1d.nz/utils/aslog"
)

// dropHandler takes every record and keeps none, so a benchmark with it times only what makes the record
type dropHandler struct{}

func (dropHandler) Enabled(context.Context, slog.Level) bool  { return true }
func (dropHandler) Handle(context.Context, slog.Record) error { return nil }
func (h dropHandler) WithAttrs([]slog.Attr) slog.Handler      { return h }
func (h dropHandler) WithGroup(string) slog.Handler           { return h }

// dropWriter is a response that keeps nothing
type dropWriter struct{ header http.Header }

func (w *dropWriter) Header() http.Header         { return w.header }
func (w *dropWriter) Write(b []byte) (int, error) { return len(b), nil }
func (w *dropWriter) WriteHeader(int)             {}

// BenchmarkRequestLog is the request log of one small Nightscout request, as every request of every router has one:
// "record" with a handler that drops the record, so only what the middleware makes, and "server" with the server's
// handlers, JSON and the buffer of the logs DB
func BenchmarkRequestLog(b *testing.B) {
	buffer := &aslog.Buffer{Full: make(chan struct{}, 1)}
	server := slog.New(aslog.ContextHandler{Handler: slogmulti.Fanout(
		slog.NewJSONHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelDebug}), aslog.BufferHandler{Buffer: buffer})})
	loggers := []struct {
		name   string
		logger *slog.Logger
	}{{"record", slog.New(dropHandler{})}, {"server", server}}
	for _, l := range loggers {
		router := chi.NewRouter()
		router.Use(withRequestLogAttrs, NewLogger(l.logger))
		router.Get("/api/v1/{collection}.json", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("[]")) })
		r := httptest.NewRequest(http.MethodGet, "http://alicezzz.ns.localhost/api/v1/entries.json?count=1", nil)
		w := &dropWriter{header: http.Header{}}
		b.Run(l.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				router.ServeHTTP(w, r)
				buffer.Take()
			}
		})
	}
}
