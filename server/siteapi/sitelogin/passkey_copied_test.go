package sitelogin

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
	"github.com/go-webauthn/webauthn/protocol/webauthncose"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/testutils"
)

// A passkey that counts its sign ins, as a security key does, signs in only when its count went up since its last sign
// in: a copy of its key answers with a count that did not. One that counts nothing, as a synced passkey, always sends 0
// and signs in. A copy warning kept before such sign ins were refused does not refuse the next.
func TestPasskeySignInRefusedWhenItsCountDidNotGoUp(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	for i, c := range []struct {
		name          string
		kept, sent    uint32
		keptWarning   bool
		signedIn      bool
		keptSignCount uint32
	}{
		{name: "count went up", kept: 5, sent: 6, signedIn: true, keptSignCount: 6},
		{name: "count the same, a copy", kept: 5, sent: 5, keptSignCount: 5},
		{name: "count went down, a copy", kept: 5, sent: 2, keptSignCount: 5},
		{name: "counts nothing", kept: 0, sent: 0, signedIn: true, keptSignCount: 0},
		{name: "count went up after a kept warning", kept: 5, sent: 6, keptWarning: true, signedIn: true, keptSignCount: 6},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Each from its own IP and site, as sign in attempts are limited to one for each
			ip := fmt.Sprintf("203.0.113.%d", 100+i)
			site, err := controlDB.CreateSite(t.Context())
			require.NoError(t, err)
			siteID := site.SiteDB.Subdomain
			admin, err := controlDB.Queries.GetSiteIdentity(t.Context(), controldb.GetSiteIdentityParams{SiteID: siteID, Name: consts.FIRST_ADMIN_NAME})
			require.NoError(t, err)

			// The admin's passkey, a P-256 key, kept with its count
			key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			require.NoError(t, err)
			public, err := key.PublicKey.ECDH()
			require.NoError(t, err)
			point := public.Bytes()
			coseKey, err := webauthncbor.Marshal(webauthncose.EC2PublicKeyData{
				PublicKeyData: webauthncose.PublicKeyData{KeyType: int64(webauthncose.EllipticKey), Algorithm: int64(webauthncose.AlgES256)},
				Curve:         int64(webauthncose.P256), XCoord: point[1:33], YCoord: point[33:]})
			require.NoError(t, err)
			credentialID := []byte(fmt.Sprintf("security key %d", i))
			r := httptest.NewRequest("POST", "/passkey/login/begin", nil)
			r.RemoteAddr = ip + ":1234"
			r = r.WithContext(httputils.CreateSiteContext(httputils.WithClientIP(r), testConfig, controlDB, site.SiteDB, nil, siteID, ip, httputils.HTTPActionWrite, httputils.AcceptTypeJSON, httputils.ContentTypeJSON))
			require.NoError(t, savePasskey(r, controlDB, &webauthn.Credential{ID: credentialID, PublicKey: coseKey,
				Authenticator: webauthn.Authenticator{SignCount: c.kept, CloneWarning: c.keptWarning}}, admin.ID, true))

			// The browser asks to sign in, and its passkey answers the challenge with its count
			begun := httptest.NewRecorder()
			POSTPasskeyLoginBegin(testConfig)(begun, r)
			require.Equal(t, 200, begun.Code, begun.Body.String())
			var options struct {
				PublicKey struct {
					Challenge string `json:"challenge"`
					RPID      string `json:"rpId"`
				} `json:"publicKey"`
			}
			require.NoError(t, json.Unmarshal(begun.Body.Bytes(), &options))
			origin := testConfig.SiteURL(siteID)
			clientData, err := json.Marshal(map[string]string{"type": "webauthn.get", "challenge": options.PublicKey.Challenge, "origin": origin})
			require.NoError(t, err)
			host, err := url.Parse(origin)
			require.NoError(t, err)
			rpHash := sha256.Sum256([]byte(host.Hostname()))
			authenticatorData := append(rpHash[:], 0x05) // the person was present and verified
			authenticatorData = binary.BigEndian.AppendUint32(authenticatorData, c.sent)
			clientHash := sha256.Sum256(clientData)
			signed := sha256.Sum256(append(append([]byte{}, authenticatorData...), clientHash[:]...))
			signature, err := ecdsa.SignASN1(rand.Reader, key, signed[:])
			require.NoError(t, err)
			b64 := base64.RawURLEncoding.EncodeToString
			answer, err := json.Marshal(map[string]any{"id": b64(credentialID), "rawId": b64(credentialID), "type": "public-key",
				"response": map[string]string{"clientDataJSON": b64(clientData), "authenticatorData": b64(authenticatorData),
					"signature": b64(signature), "userHandle": b64(passkeyUser{identity: admin}.WebAuthnID())}})
			require.NoError(t, err)

			finish := httptest.NewRequest("POST", "/passkey/login/finish", strings.NewReader(string(answer)))
			finish.RemoteAddr = r.RemoteAddr
			finish.Header.Set("Content-Type", "application/json")
			for _, cookie := range begun.Result().Cookies() {
				finish.AddCookie(cookie)
			}
			finish = finish.WithContext(httputils.CreateSiteContext(httputils.WithClientIP(finish), testConfig, controlDB, site.SiteDB, nil, siteID, ip, httputils.HTTPActionWrite, httputils.AcceptTypeJSON, httputils.ContentTypeJSON))
			finished := httptest.NewRecorder()
			POSTPasskeyLoginFinish(controlDB, testConfig)(finished, finish)

			if c.signedIn {
				require.Equal(t, 200, finished.Code, finished.Body.String())
				require.Contains(t, finished.Body.String(), `"redirect":"/"`)
			} else {
				require.Equal(t, 401, finished.Code, finished.Body.String())
			}
			// A refused sign in keeps the count it had
			kept, err := controlDB.Queries.GetSiteIdentityPasskey(t.Context(), controldb.GetSiteIdentityPasskeyParams{SiteID: siteID, CredentialID: b64(credentialID)})
			require.NoError(t, err)
			credential, err := PasskeyCredential(kept.CredentialJson)
			require.NoError(t, err)
			require.Equal(t, c.keptSignCount, credential.Authenticator.SignCount)
		})
	}
}
