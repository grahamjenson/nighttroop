package push

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"time"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/security"
)

// ErrNoCredential is a push to an app that neither its site nor the server has a credential for
var ErrNoCredential = errors.New("there is no push credential for the app")

// Alert is a notification shown on the device
type Alert struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	// Data is given to the app with the alert, at the top of an APNs push, as Loop reads a remote command from it.
	// A push with data wakes the app to act on it, and shows even in a Focus mode, as Nightscout's to Loop does.
	Data map[string]any `json:"-"`
	// CollapseID, when it has one, has the device show this alert in place of the one it shows with the same ID:
	// APNs's apns-collapse-id, at most 64 bytes, and FCM's collapse key and notification tag
	CollapseID string `json:"-"`
	// Critical sounds the alert in silent mode and in a Focus: APNs's critical interruption level and sound, which the
	// app's critical alerts entitlement lets through (else it is a usual alert), and FCM's high priority
	Critical bool `json:"-"`
	// ExpiresIn, when it has one, is how long after it is sent the push service stops trying to deliver the alert to a
	// device it cannot reach, so the device is not shown old news when it is back: APNs's apns-expiration, with
	// apns-priority 10, and FCM's ttl, in whole seconds. With none, the push service keeps it as long as it likes.
	ExpiresIn time.Duration `json:"-"`
}

// TestExpiresIn is how long a test push is delivered for: the person who sent it looks at the device now
const TestExpiresIn = 5 * time.Minute

// CredentialFor is the credential a push to the registration's app is sent with, as PushCredentialFor finds it: the
// site's own, else the server's. With none that can send it is ErrNoCredential. It is looked up before the site's push
// limit is spent, so a push that cannot be sent spends none of it.
func CredentialFor(ctx context.Context, q *controldb.Queries, registration *controldb.PushRegistration) (*controldb.PushCredential, error) {
	credential, err := q.PushCredentialFor(ctx, controldb.PushCredentialForParams{SiteID: registration.SiteID,
		Provider: string(registration.Provider), App: string(registration.App), BundleID: registration.BundleID})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err != nil || credential.SecretEnc == nil || (credential.Provider == consts.PushProviderAPNs && credential.KeyID == nil) {
		return nil, fmt.Errorf("%w %s", ErrNoCredential, registration.App)
	}
	return credential, nil
}

// Send shows the alert on the registration's device, with the credential CredentialFor finds for its app. It records
// the push, with its error, if it had one, and deletes a token the push service says is gone.
func Send(ctx context.Context, q *controldb.Queries, sec *security.SecurityConfig, credential *controldb.PushCredential, registration *controldb.PushRegistration, alert Alert) error {
	err := send(ctx, sec, credential, registration, alert)
	countPush(time.Now(), err)
	if errors.Is(err, ErrTokenGone) {
		if deleteErr := q.DeletePushRegistrationByTokenHash(ctx, controldb.DeletePushRegistrationByTokenHashParams{SiteID: registration.SiteID, TokenHash: registration.TokenHash}); deleteErr != nil {
			return errors.Join(err, deleteErr)
		}
		return err
	}
	var lastError *string
	if err != nil {
		lastError = new(err.Error()[:min(len(err.Error()), 256)])
	}
	if recordErr := q.RecordPush(ctx, controldb.RecordPushParams{ID: registration.ID, SiteID: registration.SiteID, TokenHash: registration.TokenHash, LastError: lastError}); recordErr != nil {
		return errors.Join(err, recordErr)
	}
	return err
}

// send pushes the alert with the credential, one that can send, its secret and the registration's token decrypted
func send(ctx context.Context, sec *security.SecurityConfig, credential *controldb.PushCredential, registration *controldb.PushRegistration, alert Alert) error {
	// A credential for every site, with no site of its own, is encrypted for none
	credentialSite := ""
	if credential.SiteID != nil {
		credentialSite = *credential.SiteID
	}
	secret, err := sec.DecryptFor(security.PurposePushSecret, credentialSite, *credential.SecretEnc)
	if err != nil {
		return fmt.Errorf("cannot decrypt the push credential: %w", err)
	}
	token, err := sec.DecryptFor(security.PurposePushToken, registration.SiteID, registration.TokenEnc)
	if err != nil {
		return fmt.Errorf("cannot decrypt the push token: %w", err)
	}
	if credential.Provider == consts.PushProviderFCM {
		message, android, notification := map[string]any{"token": token, "notification": alert}, map[string]any{}, map[string]any{}
		if alert.CollapseID != "" {
			android["collapse_key"], notification["tag"] = alert.CollapseID, alert.CollapseID
		}
		if alert.Critical {
			android["priority"], notification["notification_priority"], notification["default_sound"] = "HIGH", "PRIORITY_MAX", true
		}
		if alert.ExpiresIn > 0 {
			android["ttl"] = fmt.Sprintf("%ds", int64(alert.ExpiresIn.Seconds()))
		}
		if len(notification) > 0 {
			android["notification"] = notification
		}
		if len(android) > 0 {
			message["android"] = android
		}
		packed, _ := json.Marshal(map[string]any{"message": message})
		return DefaultFCM.Send(ctx, credential.ID, secret, credential.TeamOrProjectID, packed)
	}
	if credential.Provider != consts.PushProviderAPNs {
		return fmt.Errorf("pushes through %s are not sent", credential.Provider)
	}
	key, err := APNsKey(secret)
	if err != nil {
		return err
	}
	aps := map[string]any{"alert": alert, "sound": "default"}
	if alert.Data != nil {
		aps["content-available"], aps["interruption-level"] = 1, "time-sensitive"
	}
	if alert.Critical {
		aps["interruption-level"], aps["sound"] = "critical", map[string]any{"critical": 1, "name": "default", "volume": 1.0}
	}
	body := maps.Clone(alert.Data)
	if body == nil {
		body = map[string]any{}
	}
	body["aps"] = aps
	payload, _ := json.Marshal(body)
	signer := Signer{ID: credential.ID, TeamID: credential.TeamOrProjectID, KeyID: *credential.KeyID, Key: key}
	return DefaultAPNs.Send(ctx, signer, token, registration.BundleID, registration.Production, payload, alert.CollapseID, alert.ExpiresIn)
}
