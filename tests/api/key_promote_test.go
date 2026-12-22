package api_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/logsdb"
	"nighttroop.t1d.nz/models/controlmodels"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/security"
)

// control is the status and body of a control admin's request to the control plane, as JSON
func (s *rollSite) control(role consts.ControlRole, name, method, path string) (int, string) {
	token, _, err := s.config.Security.GenerateControlJWTToken(name, string(role), 0)
	require.NoError(s.t, err)
	req, err := http.NewRequest(method, "http://control.localhost"+path, nil)
	require.NoError(s.t, err)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := s.client.Do(req)
	require.NoError(s.t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(s.t, err)
	return resp.StatusCode, string(body)
}

// secrets are the stored secrets whose ciphertexts start with the prefix, by where each is
func (s *rollSite) secrets(prefix string) map[string]string {
	rows, err := s.controlDB.Queries.GetSecretsByKeyPrefix(s.t.Context(), controldb.GetSecretsByKeyPrefixParams{Prefix: prefix, Under: true, Limit: 1000})
	require.NoError(s.t, err)
	secrets := map[string]string{}
	for _, row := range rows {
		secrets[fmt.Sprint(row.Kind, " ", row.SiteID, " ", row.RowID, " ", row.Type)] = row.Enc
	}
	return secrets
}

// record is server_settings.key_sets_json, and who last changed the server settings
func (s *rollSite) record() (string, string) {
	settings, err := s.controlDB.Queries.GetServerSettings(s.t.Context())
	require.NoError(s.t, err)
	by := ""
	if settings.UpdatedByIdentityName != nil {
		by = *settings.UpdatedByIdentityName
	}
	return settings.KeySetsJson, by
}

// backupRead is whether the backup with the content is read
func (s *rollSite) backupRead(content string) bool {
	for key, has := range s.backups {
		if has == content {
			out := filepath.Join(s.t.TempDir(), "restored")
			_, found, err := s.s3.DownloadFilesFromS3(s.t.Context(), key, out)
			restored, _ := os.ReadFile(filepath.Join(out, "site.sqlite"))
			return err == nil && found && string(restored) == content
		}
	}
	s.t.Fatalf("no backup %q", content)
	return false
}

// A control admin promotes a generation of keys from the Keys page (docs/deploy/roll_keys.md), with no restart. New
// secrets, backups and sign ins use it at once. All that the generation before made still works and is not changed,
// the replica key does not move, and promoting the generation before again undoes it. A generation the server does not
// have, a disabled one, the primary, and a read only admin are refused, and change nothing.
func TestPromoteKeySet(t *testing.T) {
	s := newRollSite(t)
	sec, admin := s.config.Security, consts.FIRST_ADMIN_NAME
	// The server has KEY_SETS, 2027A, which the control DB records as the primary, and 2028A, which was added. The
	// record has a field a promote must keep.
	recorded := `{"primary":"2027A","disabled":["2026A"]}`
	require.NoError(t, s.controlDB.Queries.UpdateKeySets(t.Context(), controldb.UpdateKeySetsParams{KeySetsJson: recorded}))
	require.NoError(t, s.controlDB.LoadKeySets(t.Context()))
	require.NoError(t, sec.UseKeySets(s.generations, security.KeySets{Primary: "2027A"}))
	prefix2027, prefix2028 := s.generations[1].EncryptionKeyPrefixes()[0], s.generations[2].EncryptionKeyPrefixes()[0]
	require.Equal(t, prefix2027, sec.PrimaryKeyPrefix())
	// Only 2027A and KEY_SETS, or only 2028A and KEY_SETS, to tell which generation signed a JWT
	only := func(generation *security.Generation) *security.SecurityConfig {
		verifier := security.NewSecurityConfig("", consts.Test, s.config.HostName, false)
		require.NoError(t, verifier.UseKeySets([]*security.Generation{s.generations[0], generation}, security.KeySets{}))
		return verifier
	}
	only2027, only2028 := only(s.generations[1]), only(s.generations[2])
	site := "http://" + s.site.SiteDB.Subdomain + ".localhost"
	signedIn := func(jwt string) int {
		return s.status(http.MethodGet, site+"/settings/account", "", "Authorization", "Bearer "+jwt)
	}
	// A clinician's report link is a JWT that does not expire
	resp := s.request(admin, consts.IdentityRoleAdmin, http.MethodPost, "/settings/identities", `{"name": "doctor", "role": "clinician"}`)
	var clinician struct {
		Result struct {
			ReportLink string `json:"report_link"`
		}
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&clinician))
	require.NotEmpty(t, clinician.Result.ReportLink)
	reportOpens := func() int {
		link := clinician.Result.ReportLink
		return s.status(http.MethodGet, site+link[strings.Index(link, "/report?"):], "", "Accept", "text/html")
	}
	require.Equal(t, http.StatusOK, reportOpens())

	status, before := s.signIn(admin, s.site.AdminPassword, "123123")
	require.Equal(t, http.StatusOK, status)
	_, _, replica := sec.InUse()
	replicaKey, err := replica.ReplicaKey("control")
	require.NoError(t, err)

	// The Keys page lists the generations, and no key
	status, body := s.control(consts.ControlRoleAdmin, admin, http.MethodGet, "/keys")
	require.Equal(t, http.StatusOK, status, body)
	var page struct{ Result controlmodels.Keys }
	require.NoError(t, json.Unmarshal([]byte(body), &page), body)
	listed := struct{ Result []controlmodels.KeyGeneration }{page.Result.Generations}
	require.Equal(t, []controlmodels.KeyGeneration{
		{Name: "KEY_SETS", EnvVar: "KEY_SETS", Replica: true, CanPromote: true, EncryptionKeyPrefixes: s.generations[0].EncryptionKeyPrefixes()},
		{Name: "2027A", EnvVar: "KEY_SET_2027A", Primary: true, EncryptionKeyPrefixes: []string{prefix2027}, Secrets: int64(len(rollSiteSecrets))},
		{Name: "2028A", EnvVar: "KEY_SET_2028A", CanPromote: true, EncryptionKeyPrefixes: []string{prefix2028}},
	}, listed.Result)

	// What is refused changes nothing
	_, err = s.controlDB.CreateControlIdentity(t.Context(), "reader", consts.ControlRoleRead, nil)
	require.NoError(t, err)
	time.Sleep(2 * time.Millisecond) // a JWT issued in the millisecond its credentials were made is refused
	status, body = s.control(consts.ControlRoleRead, "reader", http.MethodGet, "/keys")
	require.Equal(t, http.StatusOK, status, "a read only admin sees the page: %s", body)
	refused := func(why string, role consts.ControlRole, name, generation string, want int, message string) {
		status, body := s.control(role, name, http.MethodPost, "/keys/"+generation+"/promote")
		require.Equal(t, want, status, "%s: %s", why, body)
		require.Contains(t, body, message, why)
		require.Equal(t, prefix2027, sec.PrimaryKeyPrefix(), why)
		now, _ := s.record()
		require.Equal(t, recorded, now, why)
	}
	refused("a read only admin", consts.ControlRoleRead, "reader", "2028A", http.StatusForbidden, "")
	refused("a generation the server does not have", consts.ControlRoleAdmin, admin, "2029A", http.StatusBadRequest, "this server has no generation of keys with that name")
	refused("the primary", consts.ControlRoleAdmin, admin, "2027A", http.StatusBadRequest, "that generation of keys is already the primary")
	recorded = `{"primary":"2027A","disabled":["2028A"]}`
	require.NoError(t, s.controlDB.Queries.UpdateKeySets(t.Context(), controldb.UpdateKeySetsParams{KeySetsJson: recorded}))
	refused("a disabled generation", consts.ControlRoleAdmin, admin, "2028A", http.StatusBadRequest, "that generation of keys is disabled")
	recorded = `{"primary":"2027A","disabled":["2026A"]}`
	require.NoError(t, s.controlDB.Queries.UpdateKeySets(t.Context(), controldb.UpdateKeySetsParams{KeySetsJson: recorded}))
	promotedEvents := func() []*logsdb.Event {
		events, err := s.controlDB.Logs.Queries.SearchEvents(t.Context(), logsdb.SearchEventsParams{Type: new("key_set_promoted"), Limit: 10})
		require.NoError(t, err)
		return events
	}
	require.Empty(t, promotedEvents())
	// The site's and the control admin's secrets, and the TOTP secret of the read only admin
	secretsBefore := s.secrets(prefix2027)
	require.Len(t, secretsBefore, len(rollSiteSecrets)+1)

	// 2028A is promoted
	status, body = s.control(consts.ControlRoleAdmin, admin, http.MethodPost, "/keys/2028A/promote")
	require.Equal(t, http.StatusOK, status, body)
	require.NoError(t, json.Unmarshal([]byte(body), &page), body)
	listed.Result = page.Result.Generations
	require.Equal(t, []bool{false, false, true}, []bool{listed.Result[0].Primary, listed.Result[1].Primary, listed.Result[2].Primary})
	require.Equal(t, []bool{true, true, false}, []bool{listed.Result[0].CanPromote, listed.Result[1].CanPromote, listed.Result[2].CanPromote},
		"each but the new primary can be promoted")
	require.True(t, listed.Result[0].Replica, "the replica generation does not move")
	now, by := s.record()
	require.Equal(t, `{"primary":"2028A","disabled":["2026A"]}`, now, "the rest of the record is kept")
	require.Equal(t, admin, by)
	events := promotedEvents()
	require.Len(t, events, 1)
	require.JSONEq(t, `{"by": "admin", "from": "2027A", "to": "2028A"}`, *events[0].Attributes)
	require.Equal(t, prefix2028, sec.PrimaryKeyPrefix(), "the server uses it at once")

	// All from before works and is not changed
	require.Equal(t, secretsBefore, s.secrets(prefix2027), "no stored secret is moved")
	require.Empty(t, s.secrets(prefix2028))
	s.works("2028A promoted")
	require.Equal(t, http.StatusOK, signedIn(before), "a sign in from before the promote")
	require.Equal(t, http.StatusOK, reportOpens(), "a report link from before the promote")
	_, _, replicaNow := sec.InUse()
	replicaKeyNow, err := replicaNow.ReplicaKey("control")
	require.NoError(t, err)
	require.Equal(t, replicaKey, replicaKeyNow, "the replica key does not move")

	// What is made now is made with 2028A
	s.created(admin, consts.IdentityRoleAdmin, "/settings/identities", `{"name": "papa", "role": "admin"}`)
	require.Len(t, s.secrets(prefix2028), 1, "the TOTP secret of the new admin")
	status, after := s.signIn(admin, s.site.AdminPassword, "123123")
	require.Equal(t, http.StatusOK, status)
	_, _, _, _, err = only2028.VerifyUserJWTToken(after)
	require.NoError(t, err, "a sign in after the promote is signed by 2028A")
	_, _, _, _, err = only2027.VerifyUserJWTToken(after)
	require.Error(t, err)
	_, _, _, _, err = only2027.VerifyUserJWTToken(before)
	require.NoError(t, err, "the sign in before it was signed by 2027A")
	s.backup("made with 2028A")

	// A restart: the recorded primary, and nothing is moved
	require.NoError(t, sec.UseKeySets(s.generations, security.KeySets{}))
	require.NoError(t, s.controlDB.LoadKeySets(t.Context()))
	require.Equal(t, prefix2028, sec.PrimaryKeyPrefix())
	counts, unreadable, err := s.controlDB.StoredSecretsByGeneration(t.Context())
	require.NoError(t, err)
	require.Empty(t, unreadable)
	require.Equal(t, map[string]int64{"2027A": int64(len(secretsBefore)), "2028A": 1}, counts)
	require.Equal(t, secretsBefore, s.secrets(prefix2027))

	// 2027A is promoted again: all made in between still works
	status, body = s.control(consts.ControlRoleAdmin, admin, http.MethodPost, "/keys/2027A/promote")
	require.Equal(t, http.StatusOK, status, body)
	now, _ = s.record()
	require.Equal(t, recorded, now)
	require.Equal(t, prefix2027, sec.PrimaryKeyPrefix())
	require.Len(t, promotedEvents(), 2)
	s.works("2027A promoted again")
	require.Equal(t, http.StatusOK, signedIn(before))
	require.Equal(t, http.StatusOK, signedIn(after), "a sign in made while 2028A was the primary")
	require.Equal(t, http.StatusOK, reportOpens())
	require.Len(t, s.secrets(prefix2028), 1, "the secret made while 2028A was the primary is not moved")
	s.created(admin, consts.IdentityRoleAdmin, "/settings/identities", `{"name": "grandpa", "role": "admin"}`)
	require.Len(t, s.secrets(prefix2027), len(secretsBefore)+1)

	// Each backup was encrypted with the file key of the primary of its time
	s.useKeySets("2027A")
	require.True(t, s.backupRead("made with the first key"))
	require.False(t, s.backupRead("made with 2028A"))
	s.useKeySets("2028A")
	require.False(t, s.backupRead("made with the first key"))
	require.True(t, s.backupRead("made with 2028A"))
}
