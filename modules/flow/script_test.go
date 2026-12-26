package flow

import (
	"testing"
	"testing/fstest"
	"time"

	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/require"
)

// Blank lines and comments are left out, and an INCLUDE is the included file's lines, each saying where it is from
func TestReadLines(t *testing.T) {
	fsys := fstest.MapFS{
		"main.http":         {Data: []byte("# a comment\nNAME first\n\n  GET http://{{ site }}/x  \nINCLUDE steps/login.steps\n// another\nASSERT_STATUS 200\n")},
		"steps/login.steps": {Data: []byte("NAME login\nPOST http://{{ site }}/login\n")},
		"bad.http":          {Data: []byte("NAME first\nINCLUDE steps/missing.steps\n")},
	}
	lines, err := ReadLines(fsys, "main.http")
	require.NoError(t, err)
	require.Equal(t, []Line{
		{Path: "main.http", Number: 2, Text: "NAME first", First: "NAME", Rest: "first"},
		{Path: "main.http", Number: 4, Text: "GET http://{{ site }}/x", First: "GET", Rest: "http://{{ site }}/x"},
		{Path: "steps/login.steps", From: []string{"main.http"}, Number: 1, Text: "NAME login", First: "NAME", Rest: "login"},
		{Path: "steps/login.steps", From: []string{"main.http"}, Number: 2, Text: "POST http://{{ site }}/login", First: "POST", Rest: "http://{{ site }}/login"},
		{Path: "main.http", Number: 7, Text: "ASSERT_STATUS 200", First: "ASSERT_STATUS", Rest: "200"},
	}, lines)

	_, err = ReadLines(fsys, "bad.http")
	require.ErrorContains(t, err, "bad.http:2: INCLUDE steps/missing.steps")
	_, err = SplitLines([]byte("INCLUDE steps/login.steps"), "inline.sio", nil)
	require.ErrorContains(t, err, "inline.sio:1: INCLUDE steps/login.steps: no files to include from")
}

// One set of helpers fills in every kind of script's values
func TestRender(t *testing.T) {
	t.Setenv("SCRIPT_TEST_PASSWORD", "hunter2")
	ctx := map[string]any{
		"server_url":   "http://127.0.0.1:1234",
		"scheme":       "https",
		"host":         "staging.example.com",
		"default_site": "abcdefgh.ns.localhost",
		"created":      map[string]any{"entries": []any{map[string]any{"sgv": 120.0, "direction": "Flat", "note": nil}}},
	}
	for input, want := range map[string]string{
		"{{ server_url }}/login":                  "http://127.0.0.1:1234/login",
		"http://{{ site }}/api":                   "http://abcdefgh.ns.localhost/api",
		`{{ dig "created.entries.0.sgv" }}`:       "120",
		`{{ dig "created.entries.0.direction" }}`: "Flat",
		`{{ replace ".ns." "." site }}`:           "abcdefgh.localhost",
		`{{ sha1 "token" }}`:                      "ee977806d7286510da8b9a7492ba58e2484c0ecc",
	} {
		got, err := Render(input, ctx)
		require.NoError(t, err, input)
		require.Equal(t, want, got, input)
	}
	_, err := Render("{{ .missing }}", ctx)
	require.Error(t, err)
	// A value that is null is refused as a missing one is, rather than written as <no value>
	_, err = Render("{{ (index .created.entries 0).note }}", ctx)
	require.ErrorContains(t, err, "has a value that is null")
	// A dig of what no step got is refused too, past a list's end, at a key that is not there or is null, or in a step
	// that did not run, rather than filled in with a word a server answers 404 to, as a step checking for 404 expects
	for _, path := range []string{"created.entries.1.sgv", "created.entry", "created.entries.0.note", "missing.0.id"} {
		_, err = Render(`http://localhost/api/v1/entries/{{ dig "`+path+`" }}`, ctx)
		require.ErrorContains(t, err, "nothing at "+path, path)
	}
	_, err = Render(`{{ env "SCRIPT_TEST_UNSET" }}`, ctx)
	require.ErrorContains(t, err, "SCRIPT_TEST_UNSET is not set")
	// A TOTP code is six digits that the secret validates now
	code, err := Render(`{{ totp "JBSWY3DPEHPK3PXP" }}`, ctx)
	require.NoError(t, err)
	require.True(t, totp.Validate(code, "JBSWY3DPEHPK3PXP"))
}

// started is one time for every step of a scenario, in each timezone, where now is the time of each step
func TestRenderStartedIsOneTimeForAScenario(t *testing.T) {
	ctx := map[string]any{}
	started := func(ctx map[string]any, zone string) time.Time {
		text, err := Render(`{{ started "`+zone+`" "`+time.RFC3339Nano+`" }}`, ctx)
		require.NoError(t, err)
		at, err := time.Parse(time.RFC3339Nano, text)
		require.NoError(t, err)
		return at
	}
	first := started(ctx, "UTC")
	time.Sleep(2 * time.Millisecond)
	later := started(ctx, "Asia/Kathmandu")
	require.True(t, first.Equal(later), "%s and %s", first, later)
	_, offset := later.Zone()
	require.Equal(t, 5*3600+45*60, offset)
	// Another scenario has its own
	require.True(t, started(map[string]any{}, "UTC").After(first))
	_, err := Render(`{{ started "Mars/Olympus" "15:04" }}`, ctx)
	require.Error(t, err)
}
