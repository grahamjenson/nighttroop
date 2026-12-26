package flow_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/grahamjenson/nighttroop/modules/flow"
	"github.com/stretchr/testify/require"
)

// thingsScript is the HTTP part of the script in the README
const thingsScript = `NAME list_things
GET {{ server_url }}/api/things
H Authorization: Bearer {{ .token }}
ASSERT_STATUS 200
ASSERT_LENGTH 2 "@"
ASSERT_EQUALS "kettle" "@0.name"
SET first {{ (index .list_things 0).name }}

NAME get_thing
GET {{ server_url }}/api/things/{{ .first }}
ASSERT_STATUS 200
ASSERT_EQUALS "kettle" "@name"
`

// The Go of the README runs its script against a test server
func TestTheExampleOfTheReadme(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/things" && r.Header.Get("Authorization") == "Bearer abc":
			_, _ = w.Write([]byte(`[{"name":"kettle"},{"name":"lamp"}]`))
		case r.URL.Path == "/api/things/kettle":
			_, _ = w.Write([]byte(`{"name":"kettle"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	script, err := flow.Parse(fstest.MapFS{"things.http": {Data: []byte(thingsScript)}}, "things.http")
	require.NoError(t, err)

	runner := &flow.Runner{Client: flow.Client(ts)}
	runner.Run(t, script, map[string]any{"server_url": ts.URL, "token": "abc"})
}
