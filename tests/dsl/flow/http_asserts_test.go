package flow

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
)

// missingExpectedEnv has the script TestAssertRefusesAMissingExpectedValue runs in a process of its own
const missingExpectedEnv = "FLOW_MISSING_EXPECTED"

// runExpectedScript runs an API script of asserts on a second request to a server that answers an id, a null note, a
// colour and its ETag
func runExpectedScript(t *testing.T, asserts string) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", "v1")
		_, _ = w.Write([]byte(`{"id": "abc", "note": null, "etag": "v1", "colour": "#ffffff", "file": ".first.id"}`))
	}))
	t.Cleanup(ts.Close)
	script := "NAME first\nGET http://localhost/\n\nNAME second\nGET http://localhost/\n" + asserts
	flow, err := Parse(fstest.MapFS{"api/test.http": {Data: []byte(script)}}, "api/test.http")
	require.NoError(t, err)
	(&Runner{Client: Client(ts)}).Run(t, flow, map[string]any{})
}

// An expected value that is looked up and not there fails its assert, rather than equal an actual value that is not
// there either, as both are then null, so a wrong name in both of them passed. null expects no value.
func TestAssertRefusesAMissingExpectedValue(t *testing.T) {
	if asserts := os.Getenv(missingExpectedEnv); asserts != "" {
		runExpectedScript(t, asserts)
		return
	}
	runExpectedScript(t, `ASSERT_EQUALS ".first.id" "@id"
ASSERT_EQUALS "@id" ".first.id"
ASSERT_EQUALS "#Etag.0" "@etag"
ASSERT_CONTAINS ".first.id" "@id"
ASSERT_EQUALS null "@note"
ASSERT_EQUALS null "@identifier"
`)
	// A text in backquotes is the text, though it starts as a path does
	runExpectedScript(t, "ASSERT_EQUALS `#ffffff` \"@colour\"\nASSERT_CONTAINS `#fff` \"@colour\"\nASSERT_EQUALS `.first.id` \"@file\"\n")

	tests := []struct {
		name, assert, want string
	}{
		{"a step's value", `ASSERT_EQUALS ".first.identifier" "@identifier"`, "nothing at .first.identifier"},
		{"a value that is null", `ASSERT_EQUALS ".first.note" "@note"`, "nothing at .first.note"},
		{"a step that did not run", `ASSERT_EQUALS ".created.id" "@identifier"`, "nothing at .created.id"},
		{"the result's value", `ASSERT_EQUALS "@identifier" ".first.identifier"`, "nothing at @identifier"},
		{"a header", `ASSERT_EQUALS "#Location.0" "@identifier"`, "nothing at #Location.0"},
		{"ASSERT_CONTAINS", `ASSERT_CONTAINS ".first.identifier" "@id"`, "nothing at .first.identifier"},
		{"a text that starts as a path does", `ASSERT_EQUALS "#ffffff" "@colour"`, "nothing at #ffffff"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			// An assert fails the test it runs in, so the script is run by this test in a process of its own
			run := exec.Command(os.Args[0], "-test.run=^TestAssertRefusesAMissingExpectedValue$")
			run.Env = append(os.Environ(), missingExpectedEnv+"="+test.assert, "NO_COLOR=1")
			output, err := run.CombinedOutput()
			require.Error(t, err, "the assert passed:\n%s", output)
			name, _, _ := strings.Cut(test.assert, " ")
			require.Contains(t, string(output), "api/test.http:6: "+name+": "+test.want+": expect null for a value that is not there")
		})
	}
}
