package check_alarms

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/push"
	"nighttroop.t1d.nz/utils/security"
	"nighttroop.t1d.nz/utils/settings"
)

// applePush is a push Apple's push service was sent, with its interruption level
type applePush struct {
	Token, CollapseID, Title, Body, Level string
}

// fakeApple is Apple's push service: it keeps each push and its headers, answers with status, and waits for hold, if
// there is one
type fakeApple struct {
	mu     sync.Mutex
	pushes []applePush
	// headers are those of each push, in the order of pushes
	headers []http.Header
	// payloads are the whole payload of each push, in the order of pushes
	payloads []map[string]any
	status   int
	hold     chan struct{}
}

func (f *fakeApple) sent() []applePush {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.pushes)
}

// headersOf are the headers of the n-th push, from 0
func (f *fakeApple) headersOf(n int) http.Header {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.headers[n]
}

func newFakeApple(t *testing.T) *fakeApple {
	fake := &fakeApple{status: http.StatusOK}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			APS struct {
				Alert push.Alert `json:"alert"`
				Level string     `json:"interruption-level"`
			} `json:"aps"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &payload)
		var whole map[string]any
		_ = json.Unmarshal(raw, &whole)
		if fake.hold != nil {
			<-fake.hold
		}
		fake.mu.Lock()
		defer fake.mu.Unlock()
		fake.pushes = append(fake.pushes, applePush{Token: strings.TrimPrefix(r.URL.Path, "/3/device/"), CollapseID: r.Header.Get("apns-collapse-id"),
			Title: payload.APS.Alert.Title, Body: payload.APS.Alert.Body, Level: payload.APS.Level})
		fake.headers = append(fake.headers, r.Header.Clone())
		fake.payloads = append(fake.payloads, whole)
		w.WriteHeader(fake.status)
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	apns := push.DefaultAPNs
	push.DefaultAPNs = &push.APNs{Client: server.Client(), Host: server.URL}
	t.Cleanup(func() { push.DefaultAPNs = apns })
	return fake
}

const (
	carerToken = "c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1"
	otherToken = "d2d2d2d2d2d2d2d2d2d2d2d2d2d2d2d2d2d2d2d2d2d2d2d2d2d2d2d2d2d2d2d2"
	loopToken  = "e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3"
)

// pushRig is a rig whose first identity has the urgent low on and T1DCarer and Loop registered, and whose second has
// no alarm on and T1DCarer registered. It is the first identity's ID and its T1DCarer registration's.
func pushRig(t *testing.T) (r *rig, identity int64, registration int64) {
	r = newRig(t)
	ctx, identities := t.Context(), r.identities()
	identity = identities[0].ID
	require.NoError(t, r.control.UpdateSiteIdentitySettings(ctx, controldb.UpdateSiteIdentitySettingsParams{ID: identity, SiteID: r.site,
		SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}}})}))
	register := func(identity int64, app, bundleID, token string) int64 {
		row, err := push.Register(ctx, r.control, r.cfg.Security, r.site, identity, push.Registration{Provider: consts.PushProviderAPNs,
			App: app, BundleID: bundleID, Token: token, Production: true})
		require.NoError(t, err)
		return row.ID
	}
	registration = register(identity, "t1dcarer", "nz.t1d.carer", carerToken)
	register(identity, "loop", "com.TEAM123456.loopkit.Loop", loopToken)
	register(identities[1].ID, "t1dcarer", "nz.t1d.carer", otherToken)
	return r, identity, registration
}

// credential gives the site an APNs key for T1DCarer and Loop
func (r *rig) credential() {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(r.t, err)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(r.t, err)
	secretEnc, err := r.cfg.Security.EncryptFor(security.PurposePushSecret, r.site, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})))
	require.NoError(r.t, err)
	_, err = r.control.CreatePushCredential(r.t.Context(), controldb.CreatePushCredentialParams{SiteID: &r.site, Name: "Apps",
		Provider: consts.PushProviderAPNs, TeamOrProjectID: "TEAM123456", KeyID: new("ABC123DEFG"), SecretEnc: &secretEnc,
		AppsJson: `["t1dcarer","loop"]`, CreatedByIdentityName: "admin"})
	require.NoError(r.t, err)
}

// pushed are the alarm transitions of the rig's time that were pushed, all the first identity's, as "alarm
// push_notification_json"
func (r *rig) pushed() []string {
	rows, err := r.alarms.AlarmTransitions(r.t.Context(), r.site, r.now.UnixMilli(), r.now.UnixMilli()+1, nil, 100)
	require.NoError(r.t, err)
	var all []string
	for _, row := range rows {
		if row.PushNotificationAt != nil {
			require.Equal(r.t, r.identities()[0].ID, row.IdentityID)
			require.Equal(r.t, r.now.UnixMilli(), *row.PushNotificationAt)
			all = append(all, row.AlarmType+" "+*row.PushNotificationJson)
		}
	}
	return all
}

// An urgent low that starts, repeats and clears is pushed each time to the identity's app that shows alarms, and to
// no other app or identity, with one collapse ID, so each push takes the place of the last, and each is recorded. Each
// says the reading that set the alarm off, repeated it or cleared it, in the site's units. Its start and repeat are
// critical alerts, and its clear is a passive one.
func TestAnAlarmIsPushedAsItStartsRepeatsAndClears(t *testing.T) {
	apple := newFakeApple(t)
	r, _, registration := pushRig(t)
	r.credential()
	row := func(kind, collapseID string, mgdl float64) string {
		packed, err := json.Marshal(db.PushNotification{Notification: kind, CollapseID: collapseID,
			Sends: []db.PushSend{{RegistrationID: registration, App: "t1dcarer"}}, ReadingMgdl: &mgdl})
		require.NoError(t, err)
		return "urgent_low " + string(packed)
	}

	r.reading(100)
	r.check(false)
	require.Empty(t, apple.sent())

	r.now = r.now.Add(5 * time.Minute)
	r.reading(50)
	r.check(false)
	sent := apple.sent()
	require.Len(t, sent, 1)
	id := sent[0].CollapseID
	require.Len(t, id, 32)
	require.Equal(t, applePush{Token: carerToken, CollapseID: id, Title: "Urgent low", Body: "Glucose 2.8 mmol/L. The alarm started on " + r.site + ".", Level: "critical"}, sent[0])
	require.Equal(t, []string{row("started", id, 50)}, r.pushed())
	t.Log(r.pushed()[0])
	require.NotContains(t, r.pushed()[0], carerToken)

	// Nothing more is pushed until its repeat is due
	r.now = r.now.Add(4 * time.Minute)
	r.check(true)
	require.Len(t, apple.sent(), 1)
	r.now = r.now.Add(time.Minute)
	r.check(true)
	require.Equal(t, applePush{Token: carerToken, CollapseID: id, Title: "Urgent low", Body: "Glucose 2.8 mmol/L. The alarm is still active on " + r.site + ".", Level: "critical"}, apple.sent()[1])
	require.Equal(t, []string{row("repeated", id, 50)}, r.pushed())

	r.now = r.now.Add(time.Minute)
	r.reading(100)
	r.check(false)
	require.Equal(t, applePush{Token: carerToken, CollapseID: id, Title: "Urgent low cleared", Body: "Glucose 5.5 mmol/L. The alarm cleared on " + r.site + ".", Level: "passive"}, apple.sent()[2])
	require.Equal(t, []string{row("cleared", id, 100)}, r.pushed())

	// The alarm's next time active has a collapse ID of its own, so it does not take the place of "cleared"
	r.now = r.now.Add(10 * time.Minute)
	r.reading(50)
	r.check(false)
	sent = apple.sent()
	require.Len(t, sent, 4, "Loop and the identity with no alarm on are pushed nothing")
	require.NotEqual(t, id, sent[3].CollapseID)
	require.Equal(t, "Urgent low", sent[3].Title)

	// A snoozed alarm repeats nothing
	r.snooze(r.identities()[0].ID, alarms.UrgentLow, r.now.Add(30*time.Minute))
	r.now = r.now.Add(10 * time.Minute)
	r.check(true)
	require.Len(t, apple.sent(), 4)
}

// With no credential for the app nothing is pushed or recorded, and the check does not fail
func TestAnAlarmIsNotPushedWithNoCredential(t *testing.T) {
	apple := newFakeApple(t)
	r, _, _ := pushRig(t)
	r.reading(50)
	require.Len(t, r.check(false), 1)
	require.Empty(t, apple.sent())
	require.Empty(t, r.pushed())
}

// An identity that turns its alarm pushes off is pushed nothing, on any app, but its alarm still alerts and notifies
// its clients; turned on again, the alarm's next repeat is pushed
func TestAnIdentityCanTurnItsAlarmPushesOff(t *testing.T) {
	apple := newFakeApple(t)
	r, identity, _ := pushRig(t)
	r.credential()
	pushes := func(on bool) {
		require.NoError(t, r.control.UpdateSiteIdentitySettings(t.Context(), controldb.UpdateSiteIdentitySettingsParams{ID: identity, SiteID: r.site,
			SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}}, Notifications: settings.Notifications{Enabled: new(on)}})}))
	}
	pushes(false)
	r.reading(50)
	require.Equal(t, notified(alarms.Started, alarms.UrgentLow, r.now), r.check(false)[identity].Notifications)
	require.Empty(t, apple.sent())
	require.Empty(t, r.pushed())

	pushes(true)
	r.now = r.now.Add(5 * time.Minute)
	r.check(true)
	require.Len(t, apple.sent(), 1)
	require.Equal(t, "Glucose 2.8 mmol/L. The alarm is still active on "+r.site+".", apple.sent()[0].Body)
}

// Alarm pushes leave half the site's push limit for Loop's remote commands: with only that half left, an alarm is not
// pushed, which is recorded, and spends none of it
func TestAlarmPushesLeaveRemoteCommandsTheirPushes(t *testing.T) {
	apple := newFakeApple(t)
	r, _, _ := pushRig(t)
	r.credential()
	limiter := r.cfg.RateLimiters.SitePushLimiter(r.site)
	half := limiter.Burst() / 2
	require.Positive(t, half)
	require.True(t, limiter.AllowN(time.Now(), limiter.Burst()-half))

	r.reading(50)
	require.Len(t, r.check(false), 1)
	require.Empty(t, apple.sent())
	require.Len(t, r.pushed(), 1)
	require.Contains(t, r.pushed()[0], `"notification":"started"`)
	require.Contains(t, r.pushed()[0], `"error":"the site's push limit is reached"`)
	require.True(t, limiter.AllowN(time.Now(), half), "the half kept for remote commands is still there")
}

// Test pushes do not use up the alarms' part of the site's push limit: when the limit refuses a test push, an alarm
// is still pushed
func TestTestPushesLeaveAlarmsTheirPushes(t *testing.T) {
	apple := newFakeApple(t)
	r, _, _ := pushRig(t)
	r.credential()
	for allowed := true; allowed; {
		allowed, _ = httputils.SiteTestPushWithinRateLimit(r.cfg, r.site)
	}

	r.reading(50)
	require.Len(t, r.check(false), 1)
	require.Len(t, apple.sent(), 1)
	require.NotContains(t, r.pushed()[0], `"error"`)
}

// A push service that fails, or does not answer, fails and delays no check: the push is sent again, and again, then
// its failure is recorded with how many times it was sent, and a check ends while its push is still being sent
func TestAFailingPushServiceDoesNotFailTheCheck(t *testing.T) {
	apple := newFakeApple(t)
	r, _, _ := pushRig(t)
	r.credential()
	apple.status = http.StatusInternalServerError
	r.reading(50)
	require.Len(t, r.check(false), 1)
	require.Len(t, apple.sent(), 3)
	require.Len(t, r.pushed(), 1)
	require.Contains(t, r.pushed()[0], `"error":"Apple refused the push: 500 ","attempts":3`)

	apple.status, apple.hold = http.StatusOK, make(chan struct{})
	r.now = r.now.Add(5 * time.Minute)
	require.NoError(t, r.checker.Check(context.Background(), true))
	require.NoError(t, r.alarms.WorkflowRunner.Run(context.Background(), r.now.UnixMilli()))
	require.Len(t, apple.sent(), 3, "the repeat's step ended before its push was answered")
	close(apple.hold)
	r.checker.pushing.Wait()
	require.Len(t, apple.sent(), 4)
	require.Contains(t, r.pushed()[0], `"notification":"repeated"`)
}
