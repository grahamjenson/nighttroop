package db

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"nighttroop.t1d.nz/data/events"
	"nighttroop.t1d.nz/data/sql/logsdb"
	"nighttroop.t1d.nz/utils/aslog"
	"nighttroop.t1d.nz/utils/config"
)

// LogsDB keeps logs, events and errors from around the server, each optionally about a site. It is not backed up,
// and Trim keeps only each table's newest rows.
type LogsDB struct {
	*logsdb.DB
	// events are the server's events, which each event recorded here is sent through
	events *events.SiteBus
	// stop ends writing aslog.Logs, and done is closed once it has written the last of them
	stop, done chan struct{}
	stopOnce   sync.Once
}

// maxMessageLength and maxAttributesLength are the longest message and attributes JSON the tables keep, but for a
// captured request's, which can be up to maxCaptureLength, and an error's, which can hold the body of the request
// that failed and can be up to maxErrorAttributesLength
const (
	maxMessageLength         = 1024
	maxAttributesLength      = 4096
	maxErrorAttributesLength = 16384
	maxCaptureLength         = 262144
)

// NewLogsDB opens the logs DB, made again, empty, if it does not open, and starts writing the server's logs to it
func NewLogsDB(ctx context.Context, cfg *config.ServerConfig) (*LogsDB, error) {
	rawDB, err := openDisposable(ctx, logsdb.GetPath(cfg), func() (*logsdb.DB, error) { return logsdb.NewDB(ctx, cfg) })
	if err != nil {
		return nil, fmt.Errorf("cannot open logs db: %w", err)
	}
	l := &LogsDB{DB: rawDB, events: cfg.Events, stop: make(chan struct{}), done: make(chan struct{})}
	go l.writeLogs()
	return l, nil
}

// writeLogs writes the server's slog logs, from aslog.Logs, to the logs table every second, or once FlushRecords are
// held, until stopped
func (l *LogsDB) writeLogs() {
	defer close(l.done)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-l.stop:
			l.flush(aslog.Logs)
			return
		case <-ticker.C:
		case <-aslog.Logs.Full:
		}
		l.flush(aslog.Logs)
	}
}

// flush writes buffer's held logs in one transaction, and how many were dropped while the buffer was full. A failure is
// written to standard error, not logged, so a broken DB does not fill the buffer with its own failures.
func (l *LogsDB) flush(buffer *aslog.Buffer) {
	records, dropped := buffer.Take()
	if dropped > 0 {
		records = append(records, aslog.Record{Time: time.Now(), Level: "warn", Message: fmt.Sprintf("Dropped %d logs while the buffer was full", dropped)})
	}
	if len(records) == 0 {
		return
	}
	ctx := context.Background()
	tx, err := l.SQLiteDB.BeginTx(ctx, nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Cannot write logs to the logs db:", err)
		return
	}
	defer tx.Rollback()
	q := l.Queries.WithTx(tx)
	for _, r := range records {
		err = q.InsertLog(ctx, logsdb.InsertLogParams{SiteID: orNil(r.SiteID), Level: r.Level, Message: r.Message, Attributes: orNil(r.Attributes),
			RequestID: orNil(r.RequestID), JobID: orNil(r.JobID), CreatedAt: r.Time.UnixMilli(),
			IdentityID: r.IdentityID, IdentityName: orNil(r.IdentityName), ControlIdentityID: r.ControlIdentityID})
		if err != nil {
			fmt.Fprintln(os.Stderr, "Cannot write logs to the logs db:", err)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		fmt.Fprintln(os.Stderr, "Cannot write logs to the logs db:", err)
	}
}

// Close writes the last of the held logs, then closes the DB
func (l *LogsDB) Close() error {
	l.stopOnce.Do(func() { close(l.stop) })
	<-l.done
	return l.DB.Close()
}

// Recording is best effort: a log, event or error that cannot be written is only logged with slog, so recording
// never fails what is being recorded. Events and errors are recorded with their own methods, in logs_records.go.

// Log records a message at a level, with any attributes
func (l *LogsDB) Log(ctx context.Context, siteID *string, level LogLevel, message string, attributes map[string]any) {
	var attrs any
	if len(attributes) > 0 {
		attrs = attributes
	}
	of := aslog.Of(ctx)
	l.record("log", l.Queries.InsertLog(ctx, logsdb.InsertLogParams{SiteID: siteID, Level: string(level), Message: truncate(message), Attributes: attributesJSON(attrs, maxAttributesLength),
		RequestID: orNil(of.RequestID), JobID: orNil(of.JobID),
		IdentityID: of.IdentityID, IdentityName: orNil(of.IdentityName), ControlIdentityID: of.ControlIdentityID, CreatedAt: time.Now().UnixMilli()}))
}

// Capture records a request and its response, with their headers and bodies, as an info log with attributes of up
// to maxCaptureLength. A page's HTML is kept as it is, not with each < and > escaped, which would make it far longer.
func (l *LogsDB) Capture(ctx context.Context, siteID *string, message string, attributes map[string]any) {
	var raw bytes.Buffer
	encoder := json.NewEncoder(&raw)
	encoder.SetEscapeHTML(false)
	captured := `{"truncated":true}`
	if encoder.Encode(attributes) == nil && raw.Len() <= maxCaptureLength {
		captured = strings.TrimSuffix(raw.String(), "\n")
	}
	of := aslog.Of(ctx)
	l.record("capture", l.Queries.InsertLog(ctx, logsdb.InsertLogParams{SiteID: siteID, Level: string(LogLevelInfo), Message: truncate(message),
		Attributes: &captured, RequestID: orNil(of.RequestID), JobID: orNil(of.JobID),
		IdentityID: of.IdentityID, IdentityName: orNil(of.IdentityName), ControlIdentityID: of.ControlIdentityID, CreatedAt: time.Now().UnixMilli()}))
}

// publish sends an event through the server's events, and keeps it in the events table when it is persisted
func (l *LogsDB) publish(ctx context.Context, event events.Event) {
	if l.events != nil {
		l.events.Publish(event.SiteID, event)
	}
	if !event.IsPersisted() {
		return
	}
	var finished *int64
	if event.FinishedAt != nil {
		finished = new(event.FinishedAt.UnixMilli())
	}
	of := aslog.Of(ctx)
	l.record("event", l.Queries.InsertEvent(ctx, logsdb.InsertEventParams{SiteID: orNil(event.SiteID), Name: string(event.Name), Attributes: attributesJSON(event.Attributes, maxAttributesLength), StartedAt: event.StartedAt.UnixMilli(), FinishedAt: finished,
		RequestID: orNil(of.RequestID), JobID: orNil(of.JobID),
		IdentityID: of.IdentityID, IdentityName: orNil(of.IdentityName), ControlIdentityID: of.ControlIdentityID}))
}

// event publishes an event about a site, or no one site when siteID is "", that happened now
func (l *LogsDB) event(ctx context.Context, siteID string, name events.Name, attributes any) {
	l.publish(ctx, events.Event{Name: name, SiteID: siteID, Attributes: attributes, StartedAt: time.Now()})
}

// finishedEvent publishes an event, about a site or no one site when siteID is "", that started at started and
// finishes now, so it can be written in a defer
func (l *LogsDB) finishedEvent(ctx context.Context, siteID string, name events.Name, started time.Time, attributes any) {
	finished := time.Now()
	l.publish(ctx, events.Event{Name: name, SiteID: siteID, Attributes: attributes, StartedAt: started, FinishedAt: &finished})
}

// orNil is nil for "", for a column that is NULL when not set
func orNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (l *LogsDB) error(ctx context.Context, siteID *string, err error, attributes any) {
	of := aslog.Of(ctx)
	l.record("error", l.Queries.InsertError(ctx, logsdb.InsertErrorParams{SiteID: siteID, Message: truncate(err.Error()), Attributes: attributesJSON(attributes, maxErrorAttributesLength),
		RequestID: orNil(of.RequestID), JobID: orNil(of.JobID),
		IdentityID: of.IdentityID, IdentityName: orNil(of.IdentityName), ControlIdentityID: of.ControlIdentityID}))
}

// Trim deletes all but each table's newest maxRows rows, then the rows older than before
func (l *LogsDB) Trim(ctx context.Context, maxRows int64, before time.Time) error {
	if _, err := l.Queries.TrimLogs(ctx, logsdb.TrimLogsParams{Keep: maxRows}); err != nil {
		return fmt.Errorf("cannot trim logs: %w", err)
	}
	if _, err := l.Queries.TrimEvents(ctx, logsdb.TrimEventsParams{Keep: maxRows}); err != nil {
		return fmt.Errorf("cannot trim events: %w", err)
	}
	if _, err := l.Queries.TrimErrors(ctx, logsdb.TrimErrorsParams{Keep: maxRows}); err != nil {
		return fmt.Errorf("cannot trim errors: %w", err)
	}
	if _, err := l.Queries.TrimLogsBefore(ctx, logsdb.TrimLogsBeforeParams{Before: before.UnixMilli()}); err != nil {
		return fmt.Errorf("cannot trim old logs: %w", err)
	}
	if _, err := l.Queries.TrimEventsBefore(ctx, logsdb.TrimEventsBeforeParams{Before: before.UnixMilli()}); err != nil {
		return fmt.Errorf("cannot trim old events: %w", err)
	}
	if _, err := l.Queries.TrimErrorsBefore(ctx, logsdb.TrimErrorsBeforeParams{Before: before.UnixMilli()}); err != nil {
		return fmt.Errorf("cannot trim old errors: %w", err)
	}
	return nil
}

func (l *LogsDB) record(what string, err error) {
	if err != nil {
		slog.Error("Cannot record "+what+" in the logs db", "error", err)
	}
}

// truncate keeps a message within the length the tables keep
func truncate(message string) string {
	if len(message) <= maxMessageLength {
		return message
	}
	return strings.ToValidUTF8(message[:maxMessageLength-3], "") + "..."
}

// attributesJSON is the attributes as JSON, nil when there are none, or a note when they are longer than maxLength
func attributesJSON(attributes any, maxLength int) *string {
	if attributes == nil {
		return nil
	}
	raw, err := json.Marshal(attributes)
	if err != nil || len(raw) > maxLength {
		raw = []byte(`{"truncated":true}`)
	}
	value := string(raw)
	return &value
}
