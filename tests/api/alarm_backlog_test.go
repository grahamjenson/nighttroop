package api_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha1"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/background/check_alarms"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/events"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/socketio"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/push"
	"nighttroop.t1d.nz/utils/security"
	"nighttroop.t1d.nz/utils/settings"
)

// recordedApplePush sends the server's Apple pushes to a server that keeps each, and is the titles of those whose
// body names a site, in their order
func recordedApplePush(t *testing.T) (titles func(site string) []string) {
	var mu sync.Mutex
	var alerts []push.Alert
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var payload struct {
			APS struct {
				Alert push.Alert `json:"alert"`
			} `json:"aps"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		mu.Lock()
		defer mu.Unlock()
		alerts = append(alerts, payload.APS.Alert)
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	apns := push.DefaultAPNs
	push.DefaultAPNs = &push.APNs{Client: server.Client(), Host: server.URL}
	t.Cleanup(func() { push.DefaultAPNs = apns })
	return func(site string) []string {
		mu.Lock()
		defer mu.Unlock()
		titles := []string{}
		for _, alert := range alerts {
			if site == "" || strings.Contains(alert.Body, " "+site+".") {
				titles = append(titles, alert.Title)
			}
		}
		return titles
	}
}

// backlogSite is a site of the server whose PWD phone has the urgent low on, and an app that its alarms are pushed to
type backlogSite struct {
	t        *testing.T
	s        *eventsSite
	id       string
	token    string
	identity int64
	db       *sitedb.Queries
}

func newBacklogSite(t *testing.T, s *eventsSite) *backlogSite {
	ctx := t.Context()
	created, err := s.controlDB.CreateSite(ctx)
	require.NoError(t, err)
	site := &backlogSite{t: t, s: s, id: created.SiteDB.Subdomain, token: created.PwdNSToken, db: created.SiteDB.Queries()}
	identity, err := s.controlDB.Queries.GetSiteIdentity(ctx, controldb.GetSiteIdentityParams{SiteID: site.id, Name: consts.FIRST_PWD_NAME})
	require.NoError(t, err)
	site.identity = identity.ID
	require.NoError(t, s.controlDB.Queries.UpdateSiteIdentitySettings(ctx, controldb.UpdateSiteIdentitySettingsParams{ID: site.identity, SiteID: site.id,
		SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}}})}))
	_, err = push.Register(ctx, s.controlDB.Queries, s.config.Security, site.id, site.identity, push.Registration{Provider: consts.PushProviderAPNs,
		App: "t1dcarer", BundleID: "nz.t1d.carer", Token: fmt.Sprintf("%064x", site.identity), Production: true})
	require.NoError(t, err)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	secretEnc, err := s.config.Security.EncryptFor(security.PurposePushSecret, site.id, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})))
	require.NoError(t, err)
	_, err = s.controlDB.Queries.CreatePushCredential(ctx, controldb.CreatePushCredentialParams{SiteID: &site.id, Name: "Apps",
		Provider: consts.PushProviderAPNs, TeamOrProjectID: "TEAM123456", KeyID: new("ABC123DEFG"), SecretEnc: &secretEnc,
		AppsJson: `["t1dcarer"]`, CreatedByIdentityName: "admin"})
	require.NoError(t, err)
	return site
}

// reading is a Nightscout entry of a glucose in mg/dL that is some minutes old
type reading [2]float64

func (r reading) doc() map[string]any {
	return map[string]any{"type": "sgv", "sgv": r[0], "date": time.Now().UnixMilli() - int64(r[1]*60000), "app": "backlog"}
}

// send sends a JSON body to the site's Nightscout API, with a JWT of its PWD phone if bearer, and is the status
func (b *backlogSite) send(path string, bearer bool, body any) int {
	raw, err := json.Marshal(body)
	require.NoError(b.t, err)
	req, err := http.NewRequest(http.MethodPost, "http://"+b.id+".ns.localhost"+path, bytes.NewReader(raw))
	require.NoError(b.t, err)
	req.Header.Set("Content-Type", "application/json")
	if bearer {
		jwt, _, err := b.s.config.Security.GenerateUserJWTToken(b.id, consts.FIRST_PWD_NAME, string(consts.IdentityRoleDevicePWDPhone), 0)
		require.NoError(b.t, err)
		req.Header.Set("Authorization", "Bearer "+jwt)
	}
	resp, err := b.s.client.Do(req)
	require.NoError(b.t, err)
	defer resp.Body.Close()
	return resp.StatusCode
}

// v1Batch sends the readings as one API v1 request
func (b *backlogSite) v1Batch(readings []reading) {
	docs := []map[string]any{}
	for _, r := range readings {
		docs = append(docs, r.doc())
	}
	require.Equal(b.t, http.StatusOK, b.send("/api/v1/entries?token="+b.token, false, docs))
}

// socketBatch sends the readings as one dbAdd of a socket of the site
func (b *backlogSite) socketBatch(readings []reading) {
	ctx, cancel := context.WithTimeout(b.t.Context(), 10*time.Second)
	defer cancel()
	client := socketio.NewClient(4)
	require.NoError(b.t, client.Open(ctx, "http://"+b.id+".ns.localhost/socket.io/?EIO=4", b.s.client))
	defer client.Close()
	require.NoError(b.t, client.Connect(ctx, "/", nil))
	secret := sha1.Sum([]byte(b.token))
	_, err := client.EmitWithAck(ctx, "/", "authorize", map[string]any{"client": "backlog", "history": 1, "from": 0, "secret": hex.EncodeToString(secret[:])})
	require.NoError(b.t, err)
	docs := []map[string]any{}
	for _, r := range readings {
		docs = append(docs, r.doc())
	}
	_, err = client.EmitWithAck(ctx, "/", "dbAdd", map[string]any{"collection": "entries", "data": docs})
	require.NoError(b.t, err)
}

// transitions are the site's alarm transitions, the newest first, as "type state reason"
func (b *backlogSite) transitions() []string {
	rows, err := db.AlarmTransitions(b.t.Context(), b.s.controlDB.Alarms.Queries, b.id, 0, math.MaxInt64, nil, 100)
	require.NoError(b.t, err)
	all := []string{}
	for _, row := range rows {
		all = append(all, row.AlarmType+" "+row.State+" "+row.Reason)
	}
	return all
}

var (
	// lowIsOver is 30 minutes of an uploader that was offline, the oldest first: an urgent low 20 minutes ago, and
	// in range now
	lowIsOver = []reading{{100, 30}, {60, 25}, {45, 20}, {50, 15}, {70, 10}, {95, 5}, {110, 0}}
	// lowNow is the same with an urgent low now
	lowNow = []reading{{100, 30}, {60, 25}, {45, 20}, {50, 15}, {70, 10}, {95, 5}, {40, 0}}
	// lowJustOver has its urgent low 6 minutes ago: not an old reading, so only the batch being one change keeps it quiet
	lowJustOver = []reading{{100, 16}, {45, 11}, {44, 6}, {110, 1}}
	// lowThreeTimes goes under the urgent low three times, and is in range now
	lowThreeTimes = []reading{{45, 60}, {100, 55}, {45, 50}, {100, 45}, {45, 40}, {100, 35}, {100, 14}, {110, 1}}
)

// A request that writes many readings is one change: the alarms are checked of all of them, not of the first ones.
// Here each change published is checked before the next document is written, as the check that a reading wakes can
// be, so a batch whose documents were published one at a time would start an alarm at its old low. An uploader's
// backlog with a low that is over pushes nothing, and one that is low now pushes "started" one time.
func TestABatchOfReadingsIsCheckedAsOneChange(t *testing.T) {
	tests := []struct {
		name     string
		write    func(*backlogSite, []reading)
		readings []reading
		want     []string
	}{
		{"v1 batch, an old low that is over", (*backlogSite).v1Batch, lowIsOver, []string{}},
		{"v1 batch, a low 6 minutes ago that is over", (*backlogSite).v1Batch, lowJustOver, []string{}},
		{"v1 batch, under the urgent low three times", (*backlogSite).v1Batch, lowThreeTimes, []string{}},
		{"v1 batch, low now", (*backlogSite).v1Batch, lowNow, []string{"Urgent low"}},
		{"socket dbAdd of a list, an old low that is over", (*backlogSite).socketBatch, lowIsOver, []string{}},
		{"socket dbAdd of a list, a low 6 minutes ago that is over", (*backlogSite).socketBatch, lowJustOver, []string{}},
		{"socket dbAdd of a list, low now", (*backlogSite).socketBatch, lowNow, []string{"Urgent low"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			titles := recordedApplePush(t)
			s := newEventsSite(t)
			site := newBacklogSite(t, s)
			checker := check_alarms.NewChecker(s.config, s.controlDB)
			// seen is how many readings the site had as each reading was published
			var seen []int
			s.config.Events.Subscribe(site.id, func(event events.Event) {
				if _, is := event.Model.(*sitedb.GlucoseReading); is {
					rows, err := site.db.SearchGlucoseReadings(context.Background(), sitedb.SearchGlucoseReadingsParams{Limit: 100})
					require.NoError(t, err)
					seen = append(seen, len(rows))
					require.NoError(t, checker.Check(context.Background(), true))
				}
			})
			test.write(site, test.readings)
			require.True(t, checker.Stop(10*time.Second))
			require.Equal(t, test.want, titles(site.id))
			require.Len(t, site.transitions(), len(test.want))
			// Each reading is still published, once all of them are stored
			want := []int{}
			for range test.readings {
				want = append(want, len(test.readings))
			}
			require.Equal(t, want, seen)
		})
	}
}

// An uploader that sends its backlog as one request for each reading, the oldest first, with the alarms checked after
// each request: an old reading starts no alarm, so a low that is over pushes nothing, and a low now pushes one time
func TestABacklogOfOneRequestForEachReadingStartsNoAlarmAtAnOldReading(t *testing.T) {
	v1 := func(b *backlogSite, r reading) {
		require.Equal(b.t, http.StatusOK, b.send("/api/v1/entries?token="+b.token, false, []map[string]any{r.doc()}))
	}
	v3 := func(b *backlogSite, r reading) {
		require.Equal(b.t, http.StatusCreated, b.send("/api/v3/entries", true, r.doc()))
	}
	tests := []struct {
		name     string
		write    func(*backlogSite, reading)
		readings []reading
		want     []string
	}{
		{"v1, an old low that is over", v1, lowIsOver, []string{}},
		{"v1, under the urgent low three times", v1, lowThreeTimes, []string{}},
		{"v1, low now", v1, lowNow, []string{"Urgent low"}},
		{"v3, an old low that is over", v3, lowIsOver, []string{}},
		{"v3, low now", v3, lowNow, []string{"Urgent low"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			titles := recordedApplePush(t)
			s := newEventsSite(t)
			site := newBacklogSite(t, s)
			checker := check_alarms.NewChecker(s.config, s.controlDB)
			for i, r := range test.readings {
				test.write(site, r)
				require.NoError(t, checker.Check(t.Context(), false))
				if i < len(test.readings)-1 {
					require.Empty(t, site.transitions(), "after the reading of %v minutes ago", r[1])
				}
			}
			require.True(t, checker.Stop(10*time.Second))
			require.Equal(t, test.want, titles(site.id))
			require.Len(t, site.transitions(), len(test.want))
		})
	}
}

// The server as it runs: each reading published wakes the check of the changes, which runs beside the request. 25
// backlogs sent as one batch, and 25 as one request for each reading, start no alarm for a low that is over, and a
// backlog that is low now is pushed at once, with no cron.
func TestBacklogsWithTheCheckOfChangesRunning(t *testing.T) {
	titles := recordedApplePush(t)
	s := newEventsSite(t)
	checker := check_alarms.NewChecker(s.config, s.controlDB)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		checker.CheckChanges(ctx)
	}()
	t.Cleanup(func() { stop(); <-done })

	for i := range 50 {
		site := newBacklogSite(t, s)
		if i%2 == 0 {
			site.v1Batch(lowIsOver)
		} else {
			for _, r := range lowIsOver {
				site.v1Batch([]reading{r})
			}
		}
		// This check waits for the one that the readings woke, if it runs, and checks what it did not
		require.NoError(t, checker.Check(t.Context(), false))
		require.Empty(t, site.transitions(), "backlog %d", i)
	}

	site := newBacklogSite(t, s)
	sent := time.Now()
	site.v1Batch(lowNow)
	require.Eventually(t, func() bool { return len(titles(site.id)) == 1 }, 5*time.Second, time.Millisecond)
	t.Log("a batch that is low now, request sent to push at the push service:", time.Since(sent))
	require.NoError(t, checker.Check(t.Context(), false))
	require.True(t, checker.Stop(10*time.Second))
	require.Equal(t, []string{"Urgent low"}, titles(site.id))
	require.Equal(t, []string{"urgent_low alerting rule"}, site.transitions())
	for _, title := range titles("") {
		require.Equal(t, "Urgent low", title)
	}
}
