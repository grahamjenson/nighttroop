package check_alarms

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/push"
	"nighttroop.t1d.nz/utils/security"
	"nighttroop.t1d.nz/utils/settings"
)

// fakeFirebase is Firebase's push service: it keeps the message of each push
type fakeFirebase struct {
	mu       sync.Mutex
	messages []map[string]any
}

func (f *fakeFirebase) sent() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.messages)
}

// firebase gives the rig's site a Firebase credential for T1DCarer, and the identity an Android phone
func (r *rig) firebase(identity int64) *fakeFirebase {
	t, fake := r.t, &fakeFirebase{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/token" {
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "access", "expires_in": 3600})
			return
		}
		var body struct {
			Message map[string]any `json:"message"`
		}
		_ = json.NewDecoder(req.Body).Decode(&body)
		fake.mu.Lock()
		defer fake.mu.Unlock()
		fake.messages = append(fake.messages, body.Message)
	}))
	t.Cleanup(server.Close)
	fcm := push.DefaultFCM
	push.DefaultFCM = &push.FCM{Client: server.Client(), Host: server.URL, TokenURL: server.URL + "/token"}
	t.Cleanup(func() { push.DefaultFCM = fcm })

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	account, _ := json.Marshal(map[string]string{"type": "service_account", "project_id": "t1d-carer", "private_key_id": "key1",
		"client_email": "push@t1d-carer.iam.gserviceaccount.com", "private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))})
	secretEnc, err := r.cfg.Security.EncryptFor(security.PurposePushSecret, r.site, string(account))
	require.NoError(t, err)
	_, err = r.control.CreatePushCredential(t.Context(), controldb.CreatePushCredentialParams{SiteID: &r.site, Name: "Android",
		Provider: consts.PushProviderFCM, TeamOrProjectID: "t1d-carer", SecretEnc: &secretEnc, AppsJson: `["t1dcarer"]`,
		CreatedByIdentityName: "admin"})
	require.NoError(t, err)
	_, err = push.Register(t.Context(), r.control, r.cfg.Security, r.site, identity, push.Registration{Provider: consts.PushProviderFCM,
		App: "t1dcarer", BundleID: "nz.t1d.carer", Token: strings.Repeat("f", 40) + ":APA91b" + strings.Repeat("x", 100)})
	require.NoError(t, err)
	return fake
}

// What an iPhone and an Android phone are told with each push of an alarm. A critical alarm (urgent low) that starts
// or repeats is a critical alert in the critical channel. An alarm that is not critical (no data) is time-sensitive, so
// a Focus does not hide it, in the alarms channel. "cleared" makes no sound, and is sent though the alarm is snoozed.
// Each has the category the app gives its Snooze action to, and what to snooze as data that does not wake the app.
func TestWhatAnAlarmPushTellsThePhone(t *testing.T) {
	apple := newFakeApple(t)
	r, identity, _ := pushRig(t)
	r.credential()
	google := r.firebase(identity)
	require.NoError(t, r.control.UpdateSiteIdentitySettings(t.Context(), controldb.UpdateSiteIdentitySettingsParams{ID: identity, SiteID: r.site,
		SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)},
			NoData: settings.TimedAlarm{Enabled: new(true), Minutes: new(int64(20))}}})}))

	critical := map[string]any{"critical": 1.0, "name": "default", "volume": 1.0}
	// pushed is the newest push, the n-th: its alarm and kind, APNs's interruption level and sound (nil is none), and
	// what FCM's android notification has more than its tag
	pushed := func(n int, alarm, kind, level string, sound any, android map[string]any) {
		t.Helper()
		require.Len(t, apple.sent(), n)
		apple.mu.Lock()
		payload := apple.payloads[n-1]
		apple.mu.Unlock()
		t.Logf("APNs %s %s: %v", alarm, kind, payload)
		aps := payload["aps"].(map[string]any)
		wantAPS := map[string]any{"alert": aps["alert"], "interruption-level": level, "category": "NIGHTTROOP_ALARM"}
		if sound != nil {
			wantAPS["sound"] = sound
		}
		require.Equal(t, map[string]any{"aps": wantAPS, "alarm_type": alarm, "kind": kind, "site": r.site}, payload)

		messages := google.sent()
		require.Len(t, messages, n)
		message := messages[n-1]
		t.Logf("FCM %s %s: %v", alarm, kind, message)
		require.Equal(t, map[string]any{"alarm_type": alarm, "kind": kind, "site": r.site}, message["data"])
		require.Equal(t, aps["alert"], message["notification"])
		apns, _ := message["apns"].(map[string]any)
		require.Equal(t, map[string]any{"aps": wantAPS}, apns["payload"], "an iPhone registered through Firebase is told what Apple is")
		collapseID := apple.headersOf(n - 1).Get("apns-collapse-id")
		headers := apns["headers"].(map[string]any)
		require.Equal(t, map[string]any{"apns-collapse-id": collapseID, "apns-priority": "10", "apns-expiration": headers["apns-expiration"]}, headers)
		require.NotEmpty(t, headers["apns-expiration"])
		android["tag"] = collapseID
		require.Equal(t, android, message["android"].(map[string]any)["notification"])
		require.Equal(t, collapseID, message["android"].(map[string]any)["collapse_key"])
		// Android in Doze delays no alarm, which is of high priority, but a clear can wait
		priority := map[bool]any{true: "HIGH", false: nil}[level != "passive"]
		require.Equal(t, priority, message["android"].(map[string]any)["priority"])
	}

	r.reading(50)
	r.check(false)
	loud := map[string]any{"channel_id": "alarms_critical", "notification_priority": "PRIORITY_MAX", "default_sound": true}
	pushed(1, "urgent_low", "started", "critical", critical, loud)
	r.now = r.now.Add(5 * time.Minute)
	r.check(true)
	pushed(2, "urgent_low", "repeated", "critical", critical, loud)

	// The alarm is snoozed, and then clears: "cleared" still takes its place on the screen, with no sound
	r.snooze(identity, alarms.UrgentLow, r.now.Add(30*time.Minute))
	r.now = r.now.Add(time.Minute)
	r.reading(100)
	r.check(false)
	quiet := map[string]any{"channel_id": "alarms", "notification_priority": "PRIORITY_LOW"}
	pushed(3, "urgent_low", "cleared", "passive", nil, quiet)

	r.now = r.now.Add(20 * time.Minute)
	r.check(true)
	pushed(4, "no_data", "started", "time-sensitive", "default", map[string]any{"channel_id": "alarms"})
	r.now = r.now.Add(15 * time.Minute)
	r.check(true)
	pushed(5, "no_data", "repeated", "time-sensitive", "default", map[string]any{"channel_id": "alarms"})
	r.reading(100)
	r.check(false)
	pushed(6, "no_data", "cleared", "passive", nil, quiet)
}
