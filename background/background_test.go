package background

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/background/check_alarms"
	"nighttroop.t1d.nz/background/cron"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/events"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/push"
	"nighttroop.t1d.nz/utils/security"
	"nighttroop.t1d.nz/utils/settings"
	"nighttroop.t1d.nz/utils/testutils"
)

// Stop waits for a running cron job, such as a backup, so it does not overlap the final backup or the DBs closing, and
// the jobs are known to run, for the readiness check, from their start to their stop
func TestStopWaitsForRunningCronJob(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	b := &BackGroundManager{db: controlDB, cron: cron.NewCron(controlDB.Jobs)}
	require.False(t, controlDB.JobsRunning.Load())
	started := make(chan struct{}, 1)
	var finished atomic.Bool
	b.cron.AddFunc("slow", "@every 1s", func(context.Context) error {
		select {
		case started <- struct{}{}:
		default:
		}
		time.Sleep(500 * time.Millisecond)
		finished.Store(true)
		return nil
	})
	b.Start()
	require.True(t, controlDB.JobsRunning.Load())
	<-started

	b.Stop()
	require.True(t, finished.Load())
	require.False(t, controlDB.JobsRunning.Load())
}

// A server that starts sends the alarm push that the server before it decided and did not send, and a server that
// stops waits for the alarm push being sent, so a deploy loses neither
func TestStartSendsAnUnsentAlarmPushAndStopWaitsForOneBeingSent(t *testing.T) {
	var got atomic.Int32
	hold := make(chan struct{})
	apple := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if got.Add(1) == 2 {
			<-hold // the second push is not answered until the server is stopping
		}
		w.WriteHeader(http.StatusOK)
	}))
	apple.EnableHTTP2 = true
	apple.StartTLS()
	t.Cleanup(apple.Close)
	apns := push.DefaultAPNs
	push.DefaultAPNs = &push.APNs{Client: apple.Client(), Host: apple.URL}
	t.Cleanup(func() { push.DefaultAPNs = apns })

	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	ctx, siteID := t.Context(), site.SiteDB.Subdomain
	identities, err := controlDB.Queries.AllSiteIdentities(ctx, controldb.AllSiteIdentitiesParams{SiteID: siteID})
	require.NoError(t, err)
	identity := identities[0].ID
	require.NoError(t, controlDB.Queries.UpdateSiteIdentitySettings(ctx, controldb.UpdateSiteIdentitySettingsParams{ID: identity, SiteID: siteID,
		SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}}})}))
	_, err = push.Register(ctx, controlDB.Queries, cfg.Security, siteID, identity, push.Registration{Provider: consts.PushProviderAPNs,
		App: "t1dcarer", BundleID: "nz.t1d.carer", Token: "c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1", Production: true})
	require.NoError(t, err)
	reading := func(mgdl float64) {
		now := time.Now().UnixMilli()
		row, err := site.SiteDB.Queries().CreateGlucoseReading(ctx, sitedb.CreateGlucoseReadingParams{ID: fmt.Sprint(now), Mgdl: mgdl, ReadingType: "sgv",
			OccurredAt: now, CreatedByIdentityName: "test"})
		require.NoError(t, err)
		cfg.Events.Publish(siteID, events.ModelChange(siteID, events.Created, row))
	}
	pushedAt := func() (at []*int64) {
		rows, err := db.AlarmTransitions(ctx, controlDB.Alarms.Queries, siteID, 0, time.Now().UnixMilli()+1, nil, 10)
		require.NoError(t, err)
		for _, row := range rows {
			at = append(at, row.PushNotificationAt)
		}
		return at
	}

	// The server before: its urgent low starts, and its push is not tried, as the site has no push credential yet
	before := check_alarms.NewChecker(cfg, controlDB)
	reading(50)
	require.NoError(t, before.Check(ctx, false))
	before.Stop(check_alarms.StopTimeout)
	require.Equal(t, []*int64{nil}, pushedAt())
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	secretEnc, err := cfg.Security.EncryptFor(security.PurposePushSecret, siteID, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})))
	require.NoError(t, err)
	_, err = controlDB.Queries.CreatePushCredential(ctx, controldb.CreatePushCredentialParams{SiteID: &siteID, Name: "Apps", Provider: consts.PushProviderAPNs,
		TeamOrProjectID: "TEAM123456", KeyID: new("ABC123DEFG"), SecretEnc: &secretEnc, AppsJson: `["t1dcarer"]`, CreatedByIdentityName: "admin"})
	require.NoError(t, err)

	b := &BackGroundManager{db: controlDB, cron: cron.NewCron(controlDB.Jobs), checker: check_alarms.NewChecker(cfg, controlDB)}
	b.Start()
	require.Eventually(t, func() bool { return got.Load() == 1 && pushedAt()[0] != nil }, 5*time.Second, 10*time.Millisecond, "the start sends it")

	// The alarm clears, and the server stops while Apple has not answered its push
	time.Sleep(2 * time.Millisecond) // a reading's ID is its time
	reading(100)
	require.Eventually(t, func() bool { return got.Load() == 2 }, 5*time.Second, 10*time.Millisecond)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		b.Stop()
	}()
	select {
	case <-stopped:
		require.Fail(t, "Stop did not wait for the alarm push")
	case <-time.After(200 * time.Millisecond):
	}
	close(hold)
	<-stopped
	require.Len(t, pushedAt(), 2)
	require.NotContains(t, pushedAt(), (*int64)(nil), "the push is recorded when Stop returns")
}
