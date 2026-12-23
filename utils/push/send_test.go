package push_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/push"
	"nighttroop.t1d.nz/utils/security"
	"nighttroop.t1d.nz/utils/testutils"
)

// sendTo is Send with the credential CredentialFor finds for the registration's app, or why there is none
func sendTo(t *testing.T, q *controldb.Queries, sec *security.SecurityConfig, registration *controldb.PushRegistration, alert push.Alert) error {
	credential, err := push.CredentialFor(t.Context(), q, registration)
	if err != nil {
		return err
	}
	return push.Send(t.Context(), q, sec, credential, registration, alert)
}

// Send pushes with the site's credential for the app, records it, and deletes a token Apple says is gone
func TestSend(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	q, siteID, sec := controlDB.Queries, site.SiteDB.Subdomain, cfg.Security
	identities, err := q.AllSiteIdentities(t.Context(), controldb.AllSiteIdentitiesParams{SiteID: siteID})
	require.NoError(t, err)

	// Apple's push service answers with the status a test sets, and keeps the alert pushed and the whole payload
	status, reason, pushed := http.StatusOK, "", ""
	var pushedPayload map[string]any
	var pushedHeaders http.Header
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			APS struct {
				Alert push.Alert `json:"alert"`
			} `json:"aps"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &payload)
		pushedPayload = nil
		_ = json.Unmarshal(raw, &pushedPayload)
		pushed, pushedHeaders = r.URL.Path+" "+payload.APS.Alert.Body, r.Header.Clone()
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"reason": reason})
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	defaultAPNs := push.DefaultAPNs
	push.DefaultAPNs = &push.APNs{Client: server.Client(), Host: server.URL}
	t.Cleanup(func() { push.DefaultAPNs = defaultAPNs })

	token := strings.Repeat("ab", 32)
	registration, err := push.Register(t.Context(), q, sec, siteID, identities[0].ID, push.Registration{Provider: consts.PushProviderAPNs,
		App: "loop", BundleID: "com.TEAM123456.loopkit.Loop", Token: token, Production: true})
	require.NoError(t, err)
	alert := push.Alert{Title: "Nighttroop", Body: "Test"}

	// Without a credential for Loop there is nothing to push with
	require.ErrorIs(t, sendTo(t, q, sec, registration, alert), push.ErrNoCredential)

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	secretEnc, err := sec.EncryptFor(security.PurposePushSecret, siteID, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})))
	require.NoError(t, err)
	_, err = q.CreatePushCredential(t.Context(), controldb.CreatePushCredentialParams{SiteID: &siteID, Name: "My Loop",
		Provider: consts.PushProviderAPNs, TeamOrProjectID: "TEAM123456", KeyID: new("ABC123DEFG"), SecretEnc: &secretEnc,
		AppsJson: `["loop"]`, CreatedByIdentityName: "admin"})
	require.NoError(t, err)

	stored := func() []*controldb.PushRegistration {
		found, err := q.SearchPushRegistrations(t.Context(), controldb.SearchPushRegistrationsParams{SiteID: siteID, Limit: 10})
		require.NoError(t, err)
		return found
	}

	// Pushed to the device token, decrypted, and recorded
	require.NoError(t, sendTo(t, q, sec, registration, alert))
	require.Equal(t, "/3/device/"+token+" Test", pushed)
	require.NotNil(t, stored()[0].LastPushedAt)
	require.Nil(t, stored()[0].LastError)
	require.Equal(t, map[string]any{"alert": map[string]any{"title": "Nighttroop", "body": "Test"}, "sound": "default"}, pushedPayload["aps"])
	require.Empty(t, pushedHeaders.Values("apns-expiration"), "an alert with no expiry says none")
	require.Empty(t, pushedHeaders.Values("apns-priority"))

	// An alert that expires says when Apple stops trying to deliver it, and that it is to be delivered at once
	require.NoError(t, sendTo(t, q, sec, registration, push.Alert{Title: "Low", ExpiresIn: 17 * time.Minute}))
	expires, err := strconv.ParseInt(pushedHeaders.Get("apns-expiration"), 10, 64)
	require.NoError(t, err)
	require.InDelta(t, time.Now().Add(17*time.Minute).Unix(), expires, 5)
	require.Equal(t, "10", pushedHeaders.Get("apns-priority"))

	// An alert's data, as Loop's remote command, is at the top of the push, which wakes the app and shows in a Focus
	command := push.Alert{Title: "Remote Bolus Entry: 1 U", Data: map[string]any{"bolus-entry": 1.0, "otp": "123456"},
		Wake: true, Level: push.TimeSensitive}
	require.NoError(t, sendTo(t, q, sec, registration, command))
	require.Equal(t, map[string]any{"bolus-entry": 1.0, "otp": "123456", "aps": map[string]any{"sound": "default",
		"alert": map[string]any{"title": "Remote Bolus Entry: 1 U", "body": ""}, "content-available": 1.0,
		"interruption-level": "time-sensitive"}}, pushedPayload)
	require.Empty(t, pushedHeaders.Values("apns-expiration"), "a remote command has its own expiry, in its data")
	require.Empty(t, pushedHeaders.Values("apns-priority"))

	// A critical alert sounds in silent mode and in a Focus
	require.NoError(t, sendTo(t, q, sec, registration, push.Alert{Title: "Urgent low", Critical: true}))
	require.Equal(t, map[string]any{"alert": map[string]any{"title": "Urgent low", "body": ""}, "interruption-level": "critical",
		"sound": map[string]any{"critical": 1.0, "name": "default", "volume": 1.0}}, pushedPayload["aps"])

	// An alarm that is not critical shows in a Focus, with its category and its data, which do not wake the app
	alarm := push.Alert{Title: "High", Level: push.TimeSensitive, Category: push.AlarmCategory,
		Data: map[string]any{"alarm_type": "high", "kind": "started", "site": siteID}}
	require.NoError(t, sendTo(t, q, sec, registration, alarm))
	require.Equal(t, map[string]any{"alarm_type": "high", "kind": "started", "site": siteID, "aps": map[string]any{"sound": "default",
		"alert": map[string]any{"title": "High", "body": ""}, "interruption-level": "time-sensitive",
		"category": "NIGHTTROOP_ALARM"}}, pushedPayload)

	// A critical alarm has them too
	alarm.Critical = true
	require.NoError(t, sendTo(t, q, sec, registration, alarm))
	require.Equal(t, map[string]any{"alert": map[string]any{"title": "High", "body": ""}, "interruption-level": "critical",
		"category": "NIGHTTROOP_ALARM", "sound": map[string]any{"critical": 1.0, "name": "default", "volume": 1.0}}, pushedPayload["aps"])

	// A passive alert, as an alarm that cleared, is shown with no sound
	require.NoError(t, sendTo(t, q, sec, registration, push.Alert{Title: "High cleared", Level: push.Passive, Category: push.AlarmCategory}))
	require.Equal(t, map[string]any{"alert": map[string]any{"title": "High cleared", "body": ""}, "interruption-level": "passive",
		"category": "NIGHTTROOP_ALARM"}, pushedPayload["aps"])

	// Refused, its error is recorded
	status, reason = http.StatusBadRequest, "TopicDisallowed"
	require.ErrorContains(t, sendTo(t, q, sec, registration, alert), "TopicDisallowed")
	require.Contains(t, *stored()[0].LastError, "TopicDisallowed")

	// A token Apple says is gone is deleted
	status, reason = http.StatusGone, "Unregistered"
	require.ErrorIs(t, sendTo(t, q, sec, registration, alert), push.ErrTokenGone)
	require.Empty(t, stored())
}

// Send pushes through Firebase with the site's service account, never sending its JWT to the token_uri in its JSON,
// records it, and deletes a token Firebase says is unregistered
func TestSendFCM(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	q, siteID, sec := controlDB.Queries, site.SiteDB.Subdomain, cfg.Security
	identities, err := q.AllSiteIdentities(t.Context(), controldb.AllSiteIdentitiesParams{SiteID: siteID})
	require.NoError(t, err)

	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("the service account's token_uri was used")
	}))
	t.Cleanup(elsewhere.Close)
	errorCode, pushed := "", ""
	var android any
	var message map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "access", "expires_in": 3600})
			return
		}
		var body struct {
			Message struct {
				Token        string     `json:"token"`
				Notification push.Alert `json:"notification"`
				Android      any        `json:"android"`
			} `json:"message"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		var whole struct {
			Message map[string]any `json:"message"`
		}
		_ = json.Unmarshal(raw, &whole)
		message = whole.Message
		android = body.Message.Android
		pushed = r.URL.Path + " " + body.Message.Token + " " + body.Message.Notification.Body
		if errorCode != "" {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"status": "NOT_FOUND",
				"details": []map[string]string{{"errorCode": errorCode}}}})
		}
	}))
	t.Cleanup(server.Close)
	defaultFCM := push.DefaultFCM
	push.DefaultFCM = &push.FCM{Client: server.Client(), Host: server.URL, TokenURL: server.URL + "/token"}
	t.Cleanup(func() { push.DefaultFCM = defaultFCM })

	token := strings.Repeat("f", 40) + ":APA91b" + strings.Repeat("x", 100)
	registration, err := push.Register(t.Context(), q, sec, siteID, identities[0].ID, push.Registration{Provider: consts.PushProviderFCM,
		App: "t1dcarer", BundleID: "nz.t1d.carer", Token: token})
	require.NoError(t, err)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	account, _ := json.Marshal(map[string]string{"type": "service_account", "project_id": "t1d-carer", "private_key_id": "key1",
		"client_email": "push@t1d-carer.iam.gserviceaccount.com", "token_uri": elsewhere.URL,
		"private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))})
	secretEnc, err := sec.EncryptFor(security.PurposePushSecret, siteID, string(account))
	require.NoError(t, err)
	_, err = q.CreatePushCredential(t.Context(), controldb.CreatePushCredentialParams{SiteID: &siteID, Name: "T1D Carer",
		Provider: consts.PushProviderFCM, TeamOrProjectID: "t1d-carer", SecretEnc: &secretEnc, AppsJson: `["t1dcarer"]`,
		CreatedByIdentityName: "admin"})
	require.NoError(t, err)

	alert := push.Alert{Title: "Nighttroop", Body: "Test"}
	require.NoError(t, sendTo(t, q, sec, registration, alert))
	require.Equal(t, "/v1/projects/t1d-carer/messages:send "+token+" Test", pushed)
	found, err := q.SearchPushRegistrations(t.Context(), controldb.SearchPushRegistrationsParams{SiteID: siteID, Limit: 10})
	require.NoError(t, err)
	require.NotNil(t, found[0].LastPushedAt)
	require.Equal(t, map[string]any{"notification": map[string]any{"channel_id": "alarms"}}, android, "an alert with no collapse ID has only its channel")
	// An iPhone registered through Firebase is sent what one registered with Apple is
	require.Equal(t, map[string]any{"headers": map[string]any{}, "payload": map[string]any{"aps": map[string]any{"sound": "default",
		"alert": map[string]any{"title": "Nighttroop", "body": "Test"}}}}, message["apns"])
	require.NotContains(t, message, "data")

	// An alert with a collapse ID takes the place of the one the device shows with the same ID
	require.NoError(t, sendTo(t, q, sec, registration, push.Alert{Title: "Low", CollapseID: "abc123"}))
	require.Equal(t, map[string]any{"collapse_key": "abc123", "notification": map[string]any{"tag": "abc123", "channel_id": "alarms"}}, android)

	// A critical alert is of high priority, and sounds
	require.NoError(t, sendTo(t, q, sec, registration, push.Alert{Title: "Low", CollapseID: "abc123", Critical: true}))
	require.Equal(t, map[string]any{"collapse_key": "abc123", "priority": "HIGH", "notification": map[string]any{"tag": "abc123",
		"notification_priority": "PRIORITY_MAX", "default_sound": true, "channel_id": "alarms_critical"}}, android)

	// An alert that expires says how long Firebase tries to deliver it for, in seconds
	require.NoError(t, sendTo(t, q, sec, registration, push.Alert{Title: "Low", CollapseID: "abc123", ExpiresIn: 7 * time.Minute}))
	require.Equal(t, map[string]any{"collapse_key": "abc123", "ttl": "420s", "notification": map[string]any{"tag": "abc123", "channel_id": "alarms"}}, android)
	require.NoError(t, sendTo(t, q, sec, registration, push.Alert{Title: "Nighttroop", ExpiresIn: push.TestExpiresIn}))
	require.Equal(t, map[string]any{"ttl": "300s", "notification": map[string]any{"channel_id": "alarms"}}, android)

	// A critical alarm is in the critical channel, with its category and its data as text. Its apns part says what the
	// android part does: the collapse ID, the expiry and the critical sound.
	alarm := push.Alert{Title: "Urgent low", Body: "Low", CollapseID: "abc123", Critical: true, ExpiresIn: 7 * time.Minute,
		Level: push.TimeSensitive, Category: push.AlarmCategory, Data: map[string]any{"alarm_type": "urgent_low", "kind": "started", "site": siteID}}
	require.NoError(t, sendTo(t, q, sec, registration, alarm))
	require.Equal(t, map[string]any{"collapse_key": "abc123", "priority": "HIGH", "ttl": "420s", "notification": map[string]any{"tag": "abc123",
		"notification_priority": "PRIORITY_MAX", "default_sound": true, "channel_id": "alarms_critical"}}, message["android"])
	require.Equal(t, map[string]any{"alarm_type": "urgent_low", "kind": "started", "site": siteID}, message["data"])
	apns := message["apns"].(map[string]any)
	require.Equal(t, map[string]any{"aps": map[string]any{"alert": map[string]any{"title": "Urgent low", "body": "Low"},
		"interruption-level": "critical", "category": "NIGHTTROOP_ALARM",
		"sound": map[string]any{"critical": 1.0, "name": "default", "volume": 1.0}}}, apns["payload"])
	headers := apns["headers"].(map[string]any)
	expires, err := strconv.ParseInt(headers["apns-expiration"].(string), 10, 64)
	require.NoError(t, err)
	require.InDelta(t, time.Now().Add(7*time.Minute).Unix(), expires, 5)
	require.Equal(t, map[string]any{"apns-collapse-id": "abc123", "apns-priority": "10", "apns-expiration": headers["apns-expiration"]}, headers)

	// An alarm that is not critical is in the alarms channel, and shows in an iPhone's Focus. It is of high priority
	// too, so Android in Doze does not delay it.
	alarm.Critical = false
	require.NoError(t, sendTo(t, q, sec, registration, alarm))
	require.Equal(t, map[string]any{"collapse_key": "abc123", "priority": "HIGH", "ttl": "420s", "notification": map[string]any{"tag": "abc123",
		"channel_id": "alarms"}}, message["android"])
	require.Equal(t, map[string]any{"alert": map[string]any{"title": "Urgent low", "body": "Low"}, "sound": "default",
		"interruption-level": "time-sensitive", "category": "NIGHTTROOP_ALARM"}, message["apns"].(map[string]any)["payload"].(map[string]any)["aps"])

	// A passive alert, as an alarm that cleared, has no sound and is of low priority
	alarm.Level = push.Passive
	require.NoError(t, sendTo(t, q, sec, registration, alarm))
	require.Equal(t, map[string]any{"collapse_key": "abc123", "ttl": "420s", "notification": map[string]any{"tag": "abc123",
		"channel_id": "alarms", "notification_priority": "PRIORITY_LOW"}}, message["android"])
	require.Equal(t, map[string]any{"alert": map[string]any{"title": "Urgent low", "body": "Low"},
		"interruption-level": "passive", "category": "NIGHTTROOP_ALARM"}, message["apns"].(map[string]any)["payload"].(map[string]any)["aps"])

	errorCode = "UNREGISTERED"
	require.ErrorIs(t, sendTo(t, q, sec, registration, alert), push.ErrTokenGone)
	found, err = q.SearchPushRegistrations(t.Context(), controldb.SearchPushRegistrationsParams{SiteID: siteID, Limit: 10})
	require.NoError(t, err)
	require.Empty(t, found)
}

// A token in upper case is the same token, and an identity with the most registrations can still register one of
// them again, as Loop does with each profile it uploads
func TestRegisterAgain(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	q, siteID := controlDB.Queries, site.SiteDB.Subdomain
	identities, err := q.AllSiteIdentities(t.Context(), controldb.AllSiteIdentitiesParams{SiteID: siteID})
	require.NoError(t, err)
	register := func(token string) (*controldb.PushRegistration, error) {
		return push.Register(t.Context(), q, cfg.Security, siteID, identities[0].ID, push.Registration{Provider: consts.PushProviderAPNs,
			App: "loop", BundleID: "com.TEAM123456.loopkit.Loop", Token: token, Production: true})
	}
	first, err := register(strings.Repeat("ab", 32))
	require.NoError(t, err)
	again, err := register(strings.Repeat("AB", 32))
	require.NoError(t, err)
	require.Equal(t, first.ID, again.ID)

	for i := 1; i < push.MaxRegistrations; i++ {
		_, err := register(fmt.Sprintf("%064x", i))
		require.NoError(t, err)
	}
	_, err = register(strings.Repeat("cd", 32))
	require.ErrorIs(t, err, push.ErrTooManyRegistrations)
	_, err = register(strings.Repeat("ab", 32))
	require.NoError(t, err)
}

// Profiles uploaded at once register their apps one at a time, so together they cannot pass an identity's most. The
// control DB is on disk, with a connection for each, as the server's is.
func TestRegisterAloneKeepsTheMost(t *testing.T) {
	cfg := *testutils.GetTestServerConfig()
	cfg.Mode, cfg.DataDir = consts.Development, t.TempDir()
	controlDB, err := db.NewControlDB(t.Context(), &cfg)
	require.NoError(t, err)
	t.Cleanup(func() { controlDB.Close() })
	site, err := controlDB.CreateSite(t.Context())
	require.NoError(t, err)
	siteID := site.SiteDB.Subdomain
	identities, err := controlDB.Queries.AllSiteIdentities(t.Context(), controldb.AllSiteIdentitiesParams{SiteID: siteID})
	require.NoError(t, err)

	var uploads sync.WaitGroup
	for i := range 3 * push.MaxRegistrations {
		uploads.Go(func() {
			_, _ = push.RegisterAlone(t.Context(), controlDB, cfg.Security, siteID, identities[0].ID, push.Registration{
				Provider: consts.PushProviderAPNs, App: "loop", BundleID: "com.TEAM123456.loopkit.Loop",
				Token: fmt.Sprintf("%064x", i+1), Production: true})
		})
	}
	uploads.Wait()

	registered, err := controlDB.Queries.SearchPushRegistrations(t.Context(), controldb.SearchPushRegistrationsParams{SiteID: siteID,
		IdentityID: &identities[0].ID, Limit: 100})
	require.NoError(t, err)
	require.Len(t, registered, push.MaxRegistrations)
}
