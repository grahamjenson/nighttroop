package nsquery

import (
	"bytes"
	"log/slog"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestQueryLogsNoCredential checks the token and the secret are never in the logs of a query, which are kept in the
// logs DB: a key sent more than once is logged by its name only, as from a client that adds its token to a URL that
// already has one, and the secret is not logged as a parameter that is not recognized
func TestQueryLogsNoCredential(t *testing.T) {
	var logs bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })

	tests := []struct {
		name   string
		query  url.Values
		logged string
	}{
		{"a token", url.Values{"token": {"1234567890abcdef"}}, ""},
		{"a secret", url.Values{"secret": {"1234567890abcdef"}}, ""},
		{"a token sent twice", url.Values{"token": {"1234567890abcdef", "fedcba0987654321"}}, "key=token count=2"},
		{"a secret sent twice", url.Values{"secret": {"1234567890abcdef", "fedcba0987654321"}}, ""},
		{"another key sent twice", url.Values{"count": {"1234567890", "2"}}, "key=count count=2"},
		{"a secret with a parameter that is not recognized", url.Values{"secret": {"1234567890abcdef"}, "rr": {"7"}}, "params=map[rr:7]"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			logs.Reset()
			values, err := ParseQueryValues(test.query)
			require.NoError(t, err)
			if test.logged == "" {
				require.Empty(t, logs.String())
			}
			require.Contains(t, logs.String(), test.logged)
			require.NotContains(t, logs.String(), "1234567890abcdef")
			require.NotContains(t, logs.String(), "fedcba0987654321")
			if test.query.Has("token") {
				require.Equal(t, "1234567890abcdef", *values.Token, "the first value is still the one used")
			}
		})
	}
}
