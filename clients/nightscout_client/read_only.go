package nightscout_client

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"nighttroop.t1d.nz/utils/httputils"
)

// ReadOnlySubject is the name of the subject that a credential that can do more than read is swapped for. Its role,
// readable, is one of Nightscout's own: it reads every collection, and writes nothing.
const ReadOnlySubject = "nighttroop"

// errCannotAddSubjects is a credential that Nightscout does not let list or add subjects
var errCannotAddSubjects = errors.New("the Nightscout credential cannot add subjects")

// subject is a Nightscout authorization subject. Nightscout makes its accessToken from its _id, so a new subject has
// its token only in the list of subjects.
type subject struct {
	ID          string   `json:"_id,omitempty"`
	Name        string   `json:"name"`
	Roles       []string `json:"roles"`
	Notes       string   `json:"notes,omitempty"`
	AccessToken string   `json:"accessToken,omitempty"`
}

// ReadOnlyToken swaps a credential that can do more than read, as the API secret or an admin's token, for the token of
// a subject that can only read, so that no admin credential of the Nightscout is kept. It uses the subject named
// ReadOnlySubject with only the readable role, and adds it if there is none. It is "" with no error if the credential
// can only read, or cannot add subjects, so the credential is kept as it is.
func (c *Client) ReadOnlyToken(ctx context.Context) (string, error) {
	var auth func(*http.Request)
	if c.jwt == nil || c.jwtExpire == nil {
		err := c.refreshJWT()
		switch {
		case errors.Is(err, ErrJWTServer):
			// Nightscout gives no JWT for the API secret
			auth = apiSecret(c.token)
		case err != nil:
			return "", err
		}
	}
	if auth == nil {
		if onlyReads(c.permissionGroups) {
			return "", nil
		}
		jwt := *c.jwt
		auth = func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+jwt) }
	}
	token, err := c.readOnlyTokenAs(ctx, auth)
	if errors.Is(err, errCannotAddSubjects) {
		return "", nil
	}
	return token, err
}

// apiSecret sends the API secret as Nightscout reads it, its SHA1 in the api-secret header
func apiSecret(secret string) func(*http.Request) {
	hash := sha1.Sum([]byte(secret))
	return func(r *http.Request) { r.Header.Set("api-secret", hex.EncodeToString(hash[:])) }
}

// readOnlyTokenAs is the token of the read only subject, added if there is none, as the credential auth sets
func (c *Client) readOnlyTokenAs(ctx context.Context, auth func(*http.Request)) (string, error) {
	var subjects []subject
	if err := c.authorization(ctx, http.MethodGet, nil, auth, &subjects); err != nil {
		return "", err
	}
	if token := readOnlyToken(subjects); token != "" {
		return token, c.checkOnlyReads(token)
	}
	added := subject{Name: ReadOnlySubject, Roles: []string{"readable"}, Notes: "Nighttroop's connector reads this Nightscout with it"}
	if err := c.authorization(ctx, http.MethodPost, &added, auth, &json.RawMessage{}); err != nil {
		return "", err
	}
	if err := c.authorization(ctx, http.MethodGet, nil, auth, &subjects); err != nil {
		return "", err
	}
	token := readOnlyToken(subjects)
	if token == "" {
		return "", errors.New("the Nightscout did not list the read only subject it added")
	}
	return token, c.checkOnlyReads(token)
}

// readOnlyToken is the token of the read only subject in the list, or "" if it has none
func readOnlyToken(subjects []subject) string {
	for _, s := range subjects {
		if s.Name == ReadOnlySubject && slices.Equal(s.Roles, []string{"readable"}) && s.AccessToken != "" {
			return s.AccessToken
		}
	}
	return ""
}

// checkOnlyReads is an error if Nightscout gives the token no JWT, or one that can do more than read
func (c *Client) checkOnlyReads(token string) error {
	jwt, err := c.jwtOf(token)
	if err != nil {
		return fmt.Errorf("the read only token does not work: %w", err)
	} else if !onlyReads(jwt.PermissionGroups) {
		return errors.New("the read only token can do more than read")
	}
	return nil
}

// onlyReads is whether each permission of each group only reads, as *:*:read. A credential with no permissions known
// is not swapped.
func onlyReads(groups [][]string) bool {
	for _, group := range groups {
		for _, permission := range group {
			if parts := strings.Split(permission, ":"); parts[len(parts)-1] != "read" {
				return false
			}
		}
	}
	return true
}

// authorization lists or adds the subjects of Nightscout's authorization API, as the credential auth sets, and
// decodes its JSON answer into out
func (c *Client) authorization(ctx context.Context, method string, body any, auth func(*http.Request), out any) error {
	var sent bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&sent).Encode(body); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+"/api/v2/authorization/subjects", &sent)
	if err != nil {
		return httputils.WithoutURL(err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return httputils.WithoutURL(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return errCannotAddSubjects
	} else if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("nightscout subjects request failed: %s", resp.Status)
	}
	data, err := httputils.ReadLimitedBody(resp.Body, maxResponseBytes)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}
