package httputils

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/getsentry/sentry-go"
	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// logRequest serves one request through a router logging as the server does, and is the request's log line as JSON
func logRequest(t *testing.T, status int, r *http.Request) map[string]any {
	t.Helper()
	var logs bytes.Buffer
	router := chi.NewRouter()
	router.Use(NewLogger(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))))
	router.Post("/things/{token}", func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body)
		w.Header().Set("Set-Cookie", "session=cookiesecret")
		w.Header().Set("X-Answer", "42")
		w.WriteHeader(status)
		w.Write([]byte("response body"))
	})
	router.ServeHTTP(httptest.NewRecorder(), r)

	var line map[string]any
	require.NoError(t, json.Unmarshal(logs.Bytes(), &line))
	return line
}

func newLoggedRequest() *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/things/pathtoken123?token=querytoken456&count=10", strings.NewReader("request body"))
	r.Header.Set("Authorization", "Bearer bearertoken111")
	r.Header.Set("X-Question", "life")
	r.Header.Set("User-Agent", "tester/1")
	r.Header.Set("Referer", "https://example.com/from")
	return r
}

// A request's log line has these attributes and no others: neither a body, a header nor the user agent
func TestRequestLogAttributes(t *testing.T) {
	line := logRequest(t, http.StatusOK, newLoggedRequest())
	assert.ElementsMatch(t, []string{"time", "level", "msg", "request", "response"}, slices.Collect(maps.Keys(line)))
	assert.Equal(t, "200: OK", line["msg"])
	assert.Equal(t, "INFO", line["level"])
	request, response := line["request"].(map[string]any), line["response"].(map[string]any)

	assert.Contains(t, request, "time")
	delete(request, "time")
	assert.Equal(t, map[string]any{
		"method":  "POST",
		"host":    "example.com",
		"path":    "/things/REDACTED",
		"query":   "count=10&token=REDACTED",
		"params":  map[string]any{"token": "REDACTED"},
		"route":   "/things/{token}",
		"referer": "https://example.com/from",
		"ip":      "192.0.2.1:1234",
		"length":  float64(len("request body")),
	}, request)

	assert.Contains(t, response, "time")
	assert.Contains(t, response, "latency")
	delete(response, "time")
	delete(response, "latency")
	assert.Equal(t, map[string]any{"status": float64(http.StatusOK), "length": float64(len("response body"))}, response)
}

func TestRequestLogLevelIsFromItsStatus(t *testing.T) {
	for _, test := range []struct {
		status int
		level  string
		msg    string
	}{
		{http.StatusOK, "INFO", "200: OK"},
		{http.StatusFound, "INFO", "302: Found"},
		{http.StatusBadRequest, "WARN", "400: Bad Request"},
		{http.StatusTooManyRequests, "WARN", "429: Too Many Requests"},
		{http.StatusInternalServerError, "ERROR", "500: Internal Server Error"},
		{http.StatusServiceUnavailable, "ERROR", "503: Service Unavailable"},
	} {
		line := logRequest(t, test.status, newLoggedRequest())
		assert.Equal(t, test.level, line["level"], "status %d", test.status)
		assert.Equal(t, test.msg, line["msg"], "status %d", test.status)
	}
}

// An emailed link's key, as a control admin's link to recover their password (/login/recover/password?id=1&key=...)
// or to verify an email, is a credential: it is in neither the log nor what is sent to Sentry
func TestRequestLogAndSentryLeaveOutALinksKey(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/things/x?id=7&key=linkkey789", strings.NewReader(""))
	request := logRequest(t, http.StatusOK, r)["request"].(map[string]any)
	assert.Equal(t, "id=7&key=REDACTED", request["query"])

	event := RedactSentryEvent(&sentry.Event{Request: &sentry.Request{URL: "https://control.example.com/login/recover/password", QueryString: "id=7&key=linkkey789"}}, nil)
	assert.Equal(t, "id=7&key=REDACTED", event.Request.QueryString)
}

// A page opened from a link with a key or token sends the link as the Referer of each file it loads, as the page of a
// control admin's link to recover their password sends for its style sheet: the log and Sentry keep the Referer
// without the credential
func TestRequestLogAndSentryLeaveOutARefererCredential(t *testing.T) {
	for referer, kept := range map[string]string{
		"https://control.example.com/login/recover/password?id=7&key=linkkey789":  "https://control.example.com/login/recover/password?id=7&key=REDACTED",
		"https://abcdefgh.ns.example.com/?token=nstoken123":                       "https://abcdefgh.ns.example.com/?token=REDACTED",
		"https://abcdefgh.ns.example.com/api/v2/authorization/request/nstoken123": "https://abcdefgh.ns.example.com/api/v2/authorization/request/REDACTED",
		"https://example.com/from?count=10":                                       "https://example.com/from?count=10",
		"https://example.com/from":                                                "https://example.com/from",
		"":                                                                        "",
	} {
		r := httptest.NewRequest(http.MethodGet, "/things/x", nil)
		r.Header.Set("Referer", referer)
		assert.Equal(t, kept, logRequest(t, http.StatusOK, r)["request"].(map[string]any)["referer"])

		event := RedactSentryEvent(&sentry.Event{Request: sentry.NewRequest(r)}, nil)
		assert.Equal(t, kept, event.Request.Headers["Referer"])
	}
}
