package push_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/push"
	"nighttroop.t1d.nz/utils/security"
	"nighttroop.t1d.nz/utils/testutils"
)

// The control DB takes any push provider, so the code is what stops one it does not know. A credential is not passed
// with one, and a registration is not kept with one: by the checks every credential and registration is kept through.
// And rows that have one all the same, as those a later version of the server wrote, send no push: not through Apple
// nor Firebase, and the push fails with an error that the device's row keeps.
func TestAPushProviderTheCodeDoesNotKnowSendsNothing(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	q, ctx, siteID, sec, webpush := controlDB.Queries, t.Context(), site.SiteDB.Subdomain, cfg.Security, consts.PushProvider("webpush")
	admin, err := q.GetSiteIdentity(ctx, controldb.GetSiteIdentityParams{SiteID: siteID, Name: consts.FIRST_ADMIN_NAME})
	require.NoError(t, err)

	require.ErrorContains(t, push.Check(push.Credential{Provider: webpush, TeamOrProjectID: "TEAM123456", Secret: "secret", Apps: []string{"loop"}}), "unknown provider")
	unknown := push.Registration{Provider: webpush, App: "loop", BundleID: "com.TEAM123456.loopkit.Loop", Token: strings.Repeat("ab", 32)}
	_, err = push.Register(ctx, q, sec, siteID, admin.ID, unknown)
	require.ErrorContains(t, err, "unknown provider")
	kept, err := q.SearchPushRegistrations(ctx, controldb.SearchPushRegistrationsParams{SiteID: siteID, Limit: 10})
	require.NoError(t, err)
	require.Empty(t, kept, "no registration was stored")

	// Rows with the provider, written past both, and push services that count what reaches them
	sent := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { sent++ }))
	t.Cleanup(server.Close)
	defaultAPNs, defaultFCM := push.DefaultAPNs, push.DefaultFCM
	push.DefaultAPNs = &push.APNs{Client: server.Client(), Host: server.URL}
	push.DefaultFCM = &push.FCM{Client: server.Client(), Host: server.URL, TokenURL: server.URL}
	t.Cleanup(func() { push.DefaultAPNs, push.DefaultFCM = defaultAPNs, defaultFCM })
	secretEnc, err := sec.EncryptFor(security.PurposePushSecret, siteID, "secret")
	require.NoError(t, err)
	_, err = q.CreatePushCredential(ctx, controldb.CreatePushCredentialParams{SiteID: &siteID, Name: "Later", Provider: webpush,
		TeamOrProjectID: "TEAM123456", SecretEnc: &secretEnc, AppsJson: `["loop"]`, CreatedByIdentityName: "admin"})
	require.NoError(t, err)
	tokenEnc, err := sec.EncryptFor(security.PurposePushToken, siteID, unknown.Token)
	require.NoError(t, err)
	registration, err := q.UpsertPushRegistration(ctx, controldb.UpsertPushRegistrationParams{SiteID: siteID, IdentityID: admin.ID, App: "loop",
		Provider: webpush, BundleID: unknown.BundleID, Production: true, TokenEnc: tokenEnc, TokenHash: push.TokenHash(unknown.Token)})
	require.NoError(t, err)

	require.ErrorContains(t, sendTo(t, q, sec, registration, push.Alert{Title: "Nighttroop", Body: "Test"}), "pushes through webpush are not sent")
	require.Zero(t, sent, "nothing was sent to a push service")
	kept, err = q.SearchPushRegistrations(ctx, controldb.SearchPushRegistrationsParams{SiteID: siteID, Limit: 10})
	require.NoError(t, err)
	require.Contains(t, *kept[0].LastError, "not sent")

	// The DB refuses only no provider, or one too long
	for _, provider := range []consts.PushProvider{"", consts.PushProvider(strings.Repeat("p", 33))} {
		_, err = q.CreatePushCredential(ctx, controldb.CreatePushCredentialParams{SiteID: &siteID, Name: "Bad", Provider: provider,
			TeamOrProjectID: "TEAM123456", AppsJson: `["loop"]`, CreatedByIdentityName: "admin"})
		require.Error(t, err)
		_, err = q.UpsertPushRegistration(ctx, controldb.UpsertPushRegistrationParams{SiteID: siteID, IdentityID: admin.ID, App: "loop",
			Provider: provider, BundleID: unknown.BundleID, TokenEnc: tokenEnc, TokenHash: push.TokenHash("other")})
		require.Error(t, err)
	}
}
