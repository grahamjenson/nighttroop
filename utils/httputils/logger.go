// ///
// Copied from https://github.com/samber/slog-chi
package httputils

import (
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

var (
	HiddenRequestHeaders = map[string]struct{}{
		"api-secret":    {}, // the Nightscout API takes a token in it
		"authorization": {},
		"cookie":        {},
		"set-cookie":    {},
		"x-auth-token":  {},
		"x-csrf-token":  {},
		"x-xsrf-token":  {},
	}
)

// credentialParams are query and route params that carry tokens; the Nightscout API takes a token as secret too,
// Engine.IO's sid is all a Socket.IO session's polls and posts carry once it is authorized, and an emailed link's key
// recovers a control admin's password or verifies an email
var credentialParams = []string{"token", "secret", "sid", "key"}

// authorizationRequestPath is where a Nightscout authorization request's path ends in its token
const authorizationRequestPath = "/authorization/request/"

// redactCredentials keeps tokens out of logs, and so out of Sentry. A Nightscout authorization request that no route
// takes, as a HEAD of it, has no token param: its token is in its path, and in the rest of it that its router matched.
func redactCredentials(path, query string, params map[string]string) (string, string) {
	for _, k := range credentialParams {
		if v := params[k]; v != "" {
			path = strings.ReplaceAll(path, v, "REDACTED")
			params[k] = "REDACTED"
		}
	}
	for k, v := range params {
		params[k] = strings.TrimPrefix(RedactPath("/"+v), "/")
	}
	return RedactPath(path), RedactQuery(query)
}

// RedactQuery replaces credential values in a raw query string
func RedactQuery(query string) string {
	values, _ := url.ParseQuery(query)
	for _, k := range credentialParams {
		if values.Has(k) {
			values.Set(k, "REDACTED")
		}
	}
	return values.Encode()
}

// RedactSentryEvent keeps tokens out of what is sent to Sentry: its request's query, its hidden headers, which Sentry
// only partly leaves out, its Referer's, and the token a Nightscout authorization request's path ends in
func RedactSentryEvent(event *sentry.Event, _ *sentry.EventHint) *sentry.Event {
	if event.Request == nil {
		return event
	}
	event.Request.QueryString = RedactQuery(event.Request.QueryString)
	for k, v := range event.Request.Headers {
		if _, hidden := HiddenRequestHeaders[strings.ToLower(k)]; hidden {
			delete(event.Request.Headers, k)
		} else if strings.EqualFold(k, "Referer") {
			event.Request.Headers[k] = RedactReferer(v)
		}
	}
	event.Request.URL = RedactPath(event.Request.URL)
	return event
}

// RedactReferer is a Referer without the credentials of its address. The page a request came from can be an emailed
// link with its key, or a Nightscout address with its token, and each file that page loads sends it as its Referer.
func RedactReferer(referer string) string {
	address, query, found := strings.Cut(RedactPath(referer), "?")
	if !found {
		return address
	}
	return address + "?" + RedactQuery(query)
}

// RedactPath is the path, or URL, without the token a Nightscout authorization request's ends in. It is for a path
// logged where no router matched it, so the route's params are not known: a request refused before its router, or a 404.
func RedactPath(path string) string {
	if before, _, found := strings.Cut(path, authorizationRequestPath); found {
		return before + authorizationRequestPath + "REDACTED"
	}
	return path
}

// NewLogger returns a `func(http.Handler) http.Handler` (middleware) that logs each request using slog: at Error
// when its status is 500 or more, at Warn when 400 or more, and at Info otherwise.
// A nil logger logs to slog.Default() as it is when each request is logged.
func NewLogger(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			path := r.URL.Path
			query := r.URL.RawQuery

			br := &bodyReader{ReadCloser: r.Body}
			r.Body = br
			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)

			defer func() {
				params := routeParams(r)
				path, query := redactCredentials(path, query, params)
				end := time.Now()

				status := ww.Status()
				attributes := []slog.Attr{
					slog.GroupAttrs("request",
						slog.Time("time", start.UTC()),
						slog.String("method", r.Method),
						slog.String("host", r.Host),
						slog.String("path", path),
						slog.String("query", query),
						slog.Any("params", params),
						slog.String("route", chi.RouteContext(r.Context()).RoutePattern()),
						slog.String("referer", RedactReferer(r.Referer())),
						slog.String("ip", r.RemoteAddr),
						slog.Int("length", br.bytes),
					),
					slog.GroupAttrs("response",
						slog.Time("time", end.UTC()),
						slog.Duration("latency", end.Sub(start)),
						slog.Int("status", status),
						slog.Int("length", ww.BytesWritten()),
					),
				}
				level := slog.LevelInfo
				switch {
				case status >= http.StatusInternalServerError:
					level = slog.LevelError
				case status >= http.StatusBadRequest:
					level = slog.LevelWarn
				}

				requestLogger := logger
				if requestLogger == nil {
					requestLogger = slog.Default()
				}
				requestLogger.LogAttrs(r.Context(), level, strconv.Itoa(status)+": "+http.StatusText(status), attributes...)
			}()

			next.ServeHTTP(ww, r)
		})
	}
}

// routeParams is the request's chi route params by name
func routeParams(r *http.Request) map[string]string {
	params := map[string]string{}
	routeContext := chi.RouteContext(r.Context())
	for i, k := range routeContext.URLParams.Keys {
		params[k] = routeContext.URLParams.Values[i]
	}
	return params
}

// bodyReader counts the bytes read of a request's body
type bodyReader struct {
	io.ReadCloser
	bytes int
}

func (r *bodyReader) Read(b []byte) (int, error) {
	n, err := r.ReadCloser.Read(b)
	r.bytes += n
	return n, err
}
