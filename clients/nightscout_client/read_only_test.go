package nightscout_client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// fakeAuthorization is a Nightscout's subjects, as its authorization API keeps them: a subject added has its
// accessToken only in the list of subjects. It lets only the credential allowed list or add them.
type fakeAuthorization struct {
	allowed  func(*http.Request) bool
	subjects []subject
	added    []subject
	hits     int
}

func (f *fakeAuthorization) serve(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits++
		w.Header().Set("Content-Type", "application/json")
		if token, ok := strings.CutPrefix(r.URL.Path, "/api/v2/authorization/request/token="); ok {
			for _, s := range f.subjects {
				if s.AccessToken == token {
					_ = json.NewEncoder(w).Encode(JWTAuthResponse{Token: "read-jwt", PermissionGroups: [][]string{{"*:*:read"}}})
					return
				}
			}
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		require.Equal(t, "/api/v2/authorization/subjects", r.URL.Path)
		if !f.allowed(r) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodPost {
			var s subject
			require.NoError(t, json.NewDecoder(r.Body).Decode(&s))
			f.added = append(f.added, s)
			s.ID = "65a1"
			_ = json.NewEncoder(w).Encode(s)
			s.AccessToken = "nighttroop-0123456789abcdef"
			f.subjects = append(f.subjects, s)
			return
		}
		_ = json.NewEncoder(w).Encode(f.subjects)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// clientWith is a client signed in to the server with a JWT that has the permission groups
func clientWith(baseURL string, groups [][]string) *Client {
	c := liveClient(baseURL)
	c.permissionGroups = groups
	return c
}

func bearer(r *http.Request) bool { return r.Header.Get("Authorization") == "Bearer jwt" }

// An admin's token is swapped for the token of a subject that only reads, which is added for it
func TestAnAdminTokenIsSwappedForAReadOnlyToken(t *testing.T) {
	f := &fakeAuthorization{allowed: bearer, subjects: []subject{{ID: "1", Name: "admin", Roles: []string{"admin"}, AccessToken: "admin-0123456789abcdef"}}}
	token, err := clientWith(f.serve(t).URL, [][]string{{"*"}}).ReadOnlyToken(context.Background())
	require.NoError(t, err)
	require.Equal(t, "nighttroop-0123456789abcdef", token)
	require.Len(t, f.added, 1)
	require.Equal(t, ReadOnlySubject, f.added[0].Name)
	require.Equal(t, []string{"readable"}, f.added[0].Roles)
}

// A read only subject added before, as by another Nighttroop site that syncs from the same Nightscout, is used again
func TestTheReadOnlySubjectIsUsedAgain(t *testing.T) {
	f := &fakeAuthorization{allowed: bearer, subjects: []subject{
		{ID: "1", Name: ReadOnlySubject, Roles: []string{"readable", "careportal"}, AccessToken: "nighttroop-aaaaaaaaaaaaaaaa"},
		{ID: "2", Name: ReadOnlySubject, Roles: []string{"readable"}, AccessToken: "nighttroop-bbbbbbbbbbbbbbbb"},
	}}
	token, err := clientWith(f.serve(t).URL, [][]string{{"api:*:admin"}}).ReadOnlyToken(context.Background())
	require.NoError(t, err)
	require.Equal(t, "nighttroop-bbbbbbbbbbbbbbbb", token)
	require.Empty(t, f.added)
}

// A token that only reads, or that cannot add subjects, is kept
func TestATokenThatOnlyReadsOrCannotAddSubjectsIsKept(t *testing.T) {
	for name, groups := range map[string][][]string{
		"only reads":        {{"*:*:read"}, {"api:entries:read", "api:treatments:read"}},
		"cannot add others": {{"*:*:read", "api:treatments:create"}},
	} {
		f := &fakeAuthorization{allowed: func(*http.Request) bool { return false }}
		srv := f.serve(t)
		token, err := clientWith(srv.URL, groups).ReadOnlyToken(context.Background())
		require.NoError(t, err, name)
		require.Empty(t, token, name)
		require.Empty(t, f.added, name)
		if name == "only reads" {
			require.Zero(t, f.hits, "a token that only reads asks nothing")
		}
	}
}

// Nightscout reads the API secret as its SHA1 in the api-secret header, which can add subjects
func TestTheAPISecretIsSwappedForAReadOnlyToken(t *testing.T) {
	sha1OfSecret := "5baa61e4c9b93f3f0682250b6cf8331b7ee68fd8" // of "password"
	f := &fakeAuthorization{allowed: func(r *http.Request) bool { return r.Header.Get("api-secret") == sha1OfSecret }}
	c := NewClient(f.serve(t).URL, "password", ClientOptions{AllowLocalAddresses: true})
	token, err := c.readOnlyTokenAs(context.Background(), apiSecret(c.token))
	require.NoError(t, err)
	require.Equal(t, "nighttroop-0123456789abcdef", token)
}

// A subject that Nightscout gives a token that does more than read is not used
func TestATokenThatDoesMoreThanReadIsNotUsed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v2/authorization/request/") {
			_ = json.NewEncoder(w).Encode(JWTAuthResponse{Token: "jwt", PermissionGroups: [][]string{{"*"}}, Exp: time.Now().Add(time.Hour).Unix()})
			return
		}
		_ = json.NewEncoder(w).Encode([]subject{{ID: "1", Name: ReadOnlySubject, Roles: []string{"readable"}, AccessToken: "nighttroop-0123456789abcdef"}})
	}))
	defer srv.Close()
	_, err := clientWith(srv.URL, [][]string{{"*"}}).ReadOnlyToken(context.Background())
	require.ErrorContains(t, err, "can do more than read")
}
