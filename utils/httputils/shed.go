package httputils

import (
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5/middleware"
)

// ShedLoad works on at most inFlight requests at once, and has at most backlog more wait up to wait for one to finish;
// past those a request is refused at once with a 503 and Retry-After, by chi's throttle. A server that falls behind,
// such as when its CPU is throttled, then answers what it can in time, rather than queueing every request until they
// all time out together. A request exempt is never held, such as a health check or a live update held open for minutes.
func ShedLoad(inFlight int, backlog int, wait time.Duration, exempt func(*http.Request) bool) func(http.Handler) http.Handler {
	throttle := middleware.ThrottleWithOpts(middleware.ThrottleOpts{Limit: inFlight, BacklogLimit: backlog, BacklogTimeout: wait,
		StatusCode: http.StatusServiceUnavailable, RetryAfterFn: func(bool) time.Duration { return retryAfter }})
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if exempt(r) {
				next.ServeHTTP(w, r)
				return
			}
			// A refused request never reaches the routers that log each request, so it is logged here, unless its
			// client went away
			served := false
			throttle(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				served = true
				next.ServeHTTP(w, r)
			})).ServeHTTP(w, r)
			if !served && r.Context().Err() == nil {
				slog.InfoContext(r.Context(), "Server busy, request refused", "path", RedactPath(r.URL.Path))
			}
		})
	}
}

// retryAfter is how soon a client refused as the server is busy is asked to try again
const retryAfter = 5 * time.Second

// RefuseBusy answers 503, to try again in a few seconds, as when the server cannot answer the request in time
func RefuseBusy(w http.ResponseWriter, r *http.Request, why string) {
	slog.InfoContext(r.Context(), "Server busy, request refused", "why", why, "path", RedactPath(r.URL.Path))
	w.Header().Set("Retry-After", strconv.Itoa(int(retryAfter.Seconds())))
	http.Error(w, "Server busy, try again shortly", http.StatusServiceUnavailable)
}

// ControlLogsDBPath is the control site's download of the logs DB, which can take minutes to copy and send
const ControlLogsDBPath = "/logs-db"

// SiteSections are the site's sections, each with its collections at /<section>/<collection>, whose live updates are
// streamed at /<section>/<collection>/events
var SiteSections = []string{"data", "settings", "presets", "logs"}

// LongLived is a request held open, a live update, a Socket.IO connection or the control site's download of the logs
// DB, or the health check, which must answer while the server is busy so it is not taken for down. It is known by its
// route alone, never by what the client says it accepts, so no other request can skip the load shedding and timeout.
func LongLived(r *http.Request) bool {
	return r.URL.Path == "/health" || strings.HasPrefix(r.URL.Path, "/socket.io/") || eventStream(r) ||
		(r.URL.Path == ControlLogsDBPath && strings.HasPrefix(r.Host, "control."))
}

// eventStream is whether a request is for a collection's live updates, GET /<section>/<collection>/events
func eventStream(r *http.Request) bool {
	parts := strings.Split(r.URL.Path, "/")
	return r.Method == http.MethodGet && len(parts) == 4 && slices.Contains(SiteSections, parts[1]) && parts[2] != "" &&
		parts[3] == "events"
}

// ShedLoadReserving is ShedLoad keeping a quarter of its requests, in flight and waiting, for those reserved, such as
// uploads from devices, so they are still worked on while the others, such as page loads, fill the rest.
//
// A request urgent gives a key for, such as a site's upload of new glucose readings, has a share before those: an
// eighth more requests in flight and a whole backlog more, taken from no other share, as each is small and quick, so
// many arriving together wait a moment rather than being refused. Each key has one request in that share at a time,
// and its others are served as if not urgent, so no one site can fill it.
func ShedLoadReserving(inFlight int, backlog int, wait time.Duration, exempt func(*http.Request) bool, reserved func(*http.Request) bool, urgent func(*http.Request) string) func(http.Handler) http.Handler {
	keptInFlight, keptBacklog := max(inFlight/4, 1), max(backlog/4, 1)
	forUrgent := ShedLoad(max(inFlight/8, 1), backlog, wait, exempt)
	forReserved := ShedLoad(keptInFlight, keptBacklog, wait, exempt)
	forRest := ShedLoad(max(inFlight-keptInFlight, 1), max(backlog-keptBacklog, 0), wait, exempt)
	var urgentKeys sync.Map // the keys with a request in the urgent share
	return func(next http.Handler) http.Handler {
		urgentNext, reservedNext, restNext := forUrgent(next), forReserved(next), forRest(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if key := urgent(r); key != "" {
				if _, held := urgentKeys.LoadOrStore(key, true); !held {
					defer urgentKeys.Delete(key)
					urgentNext.ServeHTTP(w, r)
					return
				}
			}
			if reserved(r) {
				reservedNext.ServeHTTP(w, r)
				return
			}
			restNext.ServeHTTP(w, r)
		})
	}
}
