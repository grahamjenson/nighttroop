package httputils_test

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/testutils"
)

// A busy server works on as many requests as it can, has a few more wait, and refuses the rest at once, though never
// its health check or a live update
func TestShedLoad(t *testing.T) { synctest.Test(t, shedLoad) }

func shedLoad(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 10)
	handler := httputils.ShedLoad(1, 1, 300*time.Millisecond, httputils.LongLived)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			started <- struct{}{}
			<-release
		}
		w.WriteHeader(http.StatusOK)
	}))
	serve := func(path string, accept string) chan *httptest.ResponseRecorder {
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			r := httptest.NewRequest("GET", path, nil)
			r.Header.Set("Accept", accept)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			done <- w
		}()
		return done
	}

	// One is worked on, and one waits for it
	first := serve("/slow", "")
	<-started
	waiting := serve("/fast", "")
	synctest.Wait() // it waits for a place

	// Past those it is refused at once, saying when to try again
	refused := <-serve("/fast", "")
	require.Equal(t, http.StatusServiceUnavailable, refused.Code)
	require.Equal(t, "5", refused.Header().Get("Retry-After"))

	// The health check and a live update are never held
	require.Equal(t, http.StatusOK, (<-serve("/health", "")).Code)
	require.Equal(t, http.StatusOK, (<-serve("/data/glucose/events", "text/event-stream")).Code)

	// Once the first finishes, the one waiting is worked on
	close(release)
	require.Equal(t, http.StatusOK, (<-first).Code)
	require.Equal(t, http.StatusOK, (<-waiting).Code)

	// One that waits longer than it may is refused
	release = make(chan struct{})
	slow := serve("/slow", "")
	<-started
	start := time.Now()
	require.Equal(t, http.StatusServiceUnavailable, (<-serve("/fast", "")).Code)
	require.GreaterOrEqual(t, time.Since(start), 300*time.Millisecond)
	close(release)
	require.Equal(t, http.StatusOK, (<-slow).Code)
}

// A request refused as the server is busy never reaches a router, so its path is logged as sent: the token a
// Nightscout authorization request's path ends in is left out
func TestRefusedRequestLogsNoToken(t *testing.T) {
	var logs bytes.Buffer
	testutils.UseLogHandler(t, slog.NewTextHandler(&logs, nil))
	const path = "/api/v2/authorization/request/phone-0123456789abcdef"

	httputils.RefuseBusy(httptest.NewRecorder(), httptest.NewRequest("GET", path, nil), "restoring")
	// One request is worked on, so the next is refused
	started, release := make(chan struct{}), make(chan struct{})
	shed := httputils.ShedLoad(1, 0, time.Millisecond, httputils.LongLived)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(started)
		<-release
	}))
	go shed.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/slow", nil))
	<-started
	defer close(release)
	w := httptest.NewRecorder()
	shed.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	require.Equal(t, http.StatusServiceUnavailable, w.Code)

	require.Equal(t, 2, strings.Count(logs.String(), "path=/api/v2/authorization/request/REDACTED"))
	require.NotContains(t, logs.String(), "phone-0123456789abcdef")
}

// A request is long lived by its route alone: one asking for an event stream from any other route is not, so it cannot
// skip the load shedding and timeout
func TestLongLived(t *testing.T) {
	for _, test := range []struct {
		method, url, accept string
		want                bool
	}{
		{"GET", "http://localhost/health", "", true},
		{"GET", "http://site.ns.localhost/socket.io/?EIO=4&transport=polling", "", true},
		{"POST", "http://site.ns.localhost/socket.io/?EIO=4&transport=polling", "", true},
		{"GET", "http://control.localhost" + httputils.ControlLogsDBPath, "", true},
		{"GET", "http://site.localhost/data/summary/events", "text/event-stream", true},
		{"GET", "http://site.localhost/data/alarms/events", "text/html, text/event-stream", true},
		{"GET", "http://site.localhost/settings/connectors/events", "text/event-stream", true},
		{"GET", "http://site.localhost/presets/profiles/events", "", true},
		{"GET", "http://site.localhost/logs/events/events", "", true},
		{"GET", "http://site.localhost" + httputils.ControlLogsDBPath, "", false},
		{"GET", "http://site.localhost/data/summary", "text/event-stream", false},
		{"POST", "http://site.localhost/login", "text/event-stream", false},
		{"POST", "http://control.localhost/login", "text/event-stream", false},
		{"GET", "http://site.localhost/reports/agp", "text/event-stream", false},
		{"GET", "http://site.ns.localhost/api/v1/entries", "text/event-stream", false},
		{"POST", "http://site.localhost/data/glucose/events", "text/event-stream", false},
		{"GET", "http://site.localhost/data//events", "text/event-stream", false},
		{"GET", "http://site.localhost/data/glucose/1/events", "text/event-stream", false},
		{"GET", "http://site.localhost/reports/glucose/events", "text/event-stream", false},
		{"GET", "http://site.localhost/events", "text/event-stream", false},
	} {
		r := httptest.NewRequest(test.method, test.url, nil)
		r.Header.Set("Accept", test.accept)
		require.Equal(t, test.want, httputils.LongLived(r), test.method+" "+test.url+" "+test.accept)
	}
}

// Uploads keep a share of a busy server to themselves, so they are worked on while page loads fill the rest
func TestShedLoadReserving(t *testing.T) { synctest.Test(t, shedLoadReserving) }

func shedLoadReserving(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 10)
	upload := func(r *http.Request) bool { return r.Method == http.MethodPost }
	// Of 4 in flight and none waiting, 1 is kept for uploads, with 1 to wait for it
	notUrgent := func(*http.Request) string { return "" }
	handler := httputils.ShedLoadReserving(4, 0, 300*time.Millisecond, httputils.LongLived, upload, notUrgent)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			started <- struct{}{}
			<-release
		}
		w.WriteHeader(http.StatusOK)
	}))
	serve := func(method string, path string) chan int {
		done := make(chan int, 1)
		go func() {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(method, path, nil))
			done <- w.Code
		}()
		return done
	}

	// Page loads fill the 3 that are not kept, and past those are refused
	var pages []chan int
	for range 3 {
		pages = append(pages, serve(http.MethodGet, "/slow"))
		<-started
	}
	require.Equal(t, http.StatusServiceUnavailable, <-serve(http.MethodGet, "/fast"))

	// An upload is still worked on
	require.Equal(t, http.StatusOK, <-serve(http.MethodPost, "/fast"))

	// Uploads are held to their own share: one worked on, one waiting, then refused
	slowUpload := serve(http.MethodPost, "/slow")
	<-started
	waitingUpload := serve(http.MethodPost, "/fast")
	synctest.Wait() // it waits for a place
	require.Equal(t, http.StatusServiceUnavailable, <-serve(http.MethodPost, "/fast"))

	close(release)
	for _, page := range append(pages, slowUpload, waitingUpload) {
		require.Equal(t, http.StatusOK, <-page)
	}
}

// Urgent uploads, a site's new glucose readings, have a share before the other uploads, with one place in it for each
// site, and past its queue are refused as the others are
func TestShedLoadReservingUrgent(t *testing.T) { synctest.Test(t, shedLoadReservingUrgent) }

func shedLoadReservingUrgent(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 10)
	upload := func(r *http.Request) bool { return r.Method == http.MethodPost }
	urgent := func(r *http.Request) string { return r.URL.Query().Get("site") }
	// With 8 in flight and 4 waiting: 2 uploads with 1 waiting, and 1 more urgent upload with 4 waiting
	handler := httputils.ShedLoadReserving(8, 4, 2*time.Second, httputils.LongLived, upload, urgent)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			started <- struct{}{}
			<-release
		}
		w.WriteHeader(http.StatusOK)
	}))
	serve := func(path string) chan *httptest.ResponseRecorder {
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, nil))
			done <- w
		}()
		return done
	}

	// Bulk uploads fill the uploads' share and its queue
	held := []chan *httptest.ResponseRecorder{serve("/slow"), serve("/slow")}
	<-started
	<-started
	held = append(held, serve("/fast"))
	synctest.Wait() // it waits for a place
	require.Equal(t, http.StatusServiceUnavailable, (<-serve("/fast")).Code)

	// A site's new readings are still worked on
	require.Equal(t, http.StatusOK, (<-serve("/fast?site=a")).Code)

	// A site has one place in the urgent share: while it is held, its next is an upload as any other, so refused here
	held = append(held, serve("/slow?site=a"))
	<-started
	require.Equal(t, http.StatusServiceUnavailable, (<-serve("/fast?site=a")).Code)

	// Other sites' new readings wait for it, and past the queue are refused at once, saying when to try again
	for _, site := range []string{"b", "c", "d", "e"} {
		held = append(held, serve("/fast?site="+site))
	}
	synctest.Wait() // it waits for a place
	refused := <-serve("/fast?site=f")
	require.Equal(t, http.StatusServiceUnavailable, refused.Code)
	require.Equal(t, "5", refused.Header().Get("Retry-After"))

	close(release)
	for _, request := range held {
		require.Equal(t, http.StatusOK, (<-request).Code)
	}
	// Its place is free again
	require.Equal(t, http.StatusOK, (<-serve("/fast?site=a")).Code)
}
