package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/utils/testutils"
)

// heldBody is the body of an upload that arrives slowly: its first read says the upload is worked on, then waits
type heldBody struct {
	once    sync.Once
	started chan<- struct{}
	release <-chan struct{}
	rest    io.Reader
}

func (b *heldBody) Read(p []byte) (int, error) {
	b.once.Do(func() { b.started <- struct{}{} })
	<-b.release
	return b.rest.Read(p)
}

// busyServer is the real router, with its sites' uploads sent to it
type busyServer struct {
	handler          http.Handler
	started, release chan struct{}
}

// upload sends a Nightscout API upload of length bytes, held while it is worked on if hold
func (s *busyServer) upload(site *db.SiteCreateResult, path string, body string, length int64, hold bool) chan *httptest.ResponseRecorder {
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		var reader io.Reader = strings.NewReader(body)
		if hold {
			reader = &heldBody{started: s.started, release: s.release, rest: reader}
		}
		r := httptest.NewRequest("POST", "http://"+site.SiteDB.Subdomain+".ns.localhost"+path+"?token="+site.PwdNSToken, reader)
		r.ContentLength = length
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.handler.ServeHTTP(w, r)
		done <- w
	}()
	return done
}

func (s *busyServer) reading(site *db.SiteCreateResult, hold bool) chan *httptest.ResponseRecorder {
	body := fmt.Sprintf(`[{"type":"sgv","sgv":45,"date":%d}]`, time.Now().UnixMilli())
	return s.upload(site, "/api/v1/entries", body, int64(len(body)), hold)
}

func newBusyServer(t *testing.T, inFlightPerCPU int, backlogPerCPU int) (*busyServer, *db.ControlDB, *db.SiteCreateResult) {
	base, controlDB, site := testutils.NewControlDBWithSite(t)
	config := *base
	config.RequestsInFlightPerCPU, config.RequestsBacklogPerCPU = inFlightPerCPU, backlogPerCPU
	return &busyServer{handler: GetMainHandler(controlDB, &config), started: make(chan struct{}, 1000), release: make(chan struct{})}, controlDB, site
}

// One site's bulk uploads, a backfill, treatments and device statuses, fill the uploads' share of a busy server and
// its queue. Another site's new glucose reading is still stored at once, not refused until its uploader tries again.
func TestANewReadingIsNotRefusedBehindBulkUploads(t *testing.T) {
	server, controlDB, bulk := newBusyServer(t, 8, 4)
	cpus := runtime.GOMAXPROCS(0)
	inFlight, waiting := 8*cpus/4, 4*cpus/4

	var uploads []chan *httptest.ResponseRecorder
	for i := range inFlight + waiting {
		path := []string{"/api/v1/entries", "/api/v1/treatments", "/api/v1/devicestatus"}[i%3]
		uploads = append(uploads, server.upload(bulk, path, "[]", 1<<20, true))
	}
	for range inFlight {
		<-server.started
	}
	time.Sleep(300 * time.Millisecond) // the rest are waiting

	// The share is full: one more bulk upload is refused, to try again in 5 seconds
	refused := <-server.upload(bulk, "/api/v1/treatments", "[]", 1<<20, false)
	require.Equal(t, http.StatusServiceUnavailable, refused.Code)
	require.Equal(t, "5", refused.Header().Get("Retry-After"))

	other, err := controlDB.CreateSite(t.Context())
	require.NoError(t, err)
	sent := time.Now()
	stored := <-server.reading(other, false)
	require.Equal(t, http.StatusOK, stored.Code, stored.Body.String())
	require.Less(t, time.Since(sent), 4*time.Second, "it did not wait in the uploads' queue")
	totals, err := other.SiteDB.Queries().GlucoseReadingTotals(t.Context())
	require.NoError(t, err)
	require.EqualValues(t, 1, totals.Total)

	close(server.release)
	for _, upload := range uploads {
		<-upload
	}
}

// New readings have a share and a queue of their own, and past those the server still refuses: many sites whose
// readings arrive slowly cannot have it work on more than it can
func TestNewReadingsAreRefusedPastTheirShare(t *testing.T) {
	server, controlDB, _ := newBusyServer(t, 8, 1)
	cpus := runtime.GOMAXPROCS(0) // 8 divided by 8 a CPU are in flight, and 1 a CPU waits
	site := func() *db.SiteCreateResult {
		created, err := controlDB.CreateSite(t.Context())
		require.NoError(t, err)
		return created
	}
	var readings []chan *httptest.ResponseRecorder
	for range cpus {
		readings = append(readings, server.reading(site(), true))
		<-server.started
	}
	for range cpus {
		readings = append(readings, server.reading(site(), true))
	}
	time.Sleep(300 * time.Millisecond) // those are waiting

	refused := <-server.reading(site(), false)
	require.Equal(t, http.StatusServiceUnavailable, refused.Code)
	require.Equal(t, "5", refused.Header().Get("Retry-After"))

	close(server.release)
	for _, reading := range readings {
		stored := <-reading
		require.Equal(t, http.StatusOK, stored.Code, stored.Body.String())
	}
}

// Only a small upload of glucose readings to a site's Nightscout API, which says its length, is one of new readings
func TestNewReadingsSite(t *testing.T) {
	allowed := []string{"nt.example.com"}
	tests := []struct {
		method, host, path string
		length             int64
		want               string
	}{
		{"POST", "abcdefgh.ns.nt.example.com", "/api/v1/entries", 300, "abcdefgh"},
		{"POST", "abcdefgh.ns.nt.example.com:443", "/api/v1/entries.json", maxNewReadingsBytes, "abcdefgh"},
		{"POST", "abcdefgh.ns.nt.example.com", "/api/v3/entries", 300, "abcdefgh"},
		{"POST", "abcdefgh.ns.nt.example.com", "/api/v1/entries", maxNewReadingsBytes + 1, ""},
		{"POST", "abcdefgh.ns.nt.example.com", "/api/v1/entries", -1, ""},
		{"POST", "abcdefgh.ns.nt.example.com", "/api/v1/entries", 0, ""},
		{"POST", "abcdefgh.ns.nt.example.com", "/api/v1/treatments", 300, ""},
		{"POST", "abcdefgh.ns.nt.example.com", "/api/v1/devicestatus", 300, ""},
		{"DELETE", "abcdefgh.ns.nt.example.com", "/api/v1/entries", 300, ""},
		{"GET", "abcdefgh.ns.nt.example.com", "/api/v1/entries", 300, ""},
		{"POST", "abcdefgh.nt.example.com", "/api/v1/entries", 300, ""},
		{"POST", "ABCDEFGH.ns.nt.example.com", "/api/v1/entries", 300, ""},
		{"POST", "abcdefgh.ns.evil.com", "/api/v1/entries", 300, ""},
	}
	for _, tt := range tests {
		r := httptest.NewRequest(tt.method, tt.path, nil)
		r.Host, r.ContentLength = tt.host, tt.length
		require.Equal(t, tt.want, newReadingsSite(r, allowed), "%s %s%s %d", tt.method, tt.host, tt.path, tt.length)
	}
}
