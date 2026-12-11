package nscollections

import (
	"bytes"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/server/nightscoutapi/nsutils"
	"nighttroop.t1d.nz/utils/testutils"
)

// A settings request with no identifier, or with one that is not the URL's, is its client's mistake, so it is logged as
// info, not as the server's error, and without the document sent, which is the person's data
func TestSettingsIdentifierMistakeIsLoggedWithoutTheDocument(t *testing.T) {
	settings := NewSettingsCollection()
	tests := []struct {
		name string
		send func(document map[string]any) *nsutils.HTTPError
		want *nsutils.HTTPError
	}{
		{"create with no identifier", func(document map[string]any) *nsutils.HTTPError {
			_, _, herr := settings.Create(t.Context(), nil, document)
			return herr
		}, nsutils.ErrNotFound},
		{"replace with no identifier", func(document map[string]any) *nsutils.HTTPError {
			_, _, herr := settings.Replace(t.Context(), nil, "", document, false)
			return herr
		}, nsutils.ErrNotFound},
		{"replace with another identifier", func(document map[string]any) *nsutils.HTTPError {
			document["identifier"] = "timezone"
			_, _, herr := settings.Replace(t.Context(), nil, "units", document, false)
			return herr
		}, nsutils.ErrBadRequest},
		{"patch with no identifier", func(document map[string]any) *nsutils.HTTPError {
			_, herr := settings.Patch(t.Context(), nil, "", document)
			return herr
		}, nsutils.ErrNotFound},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var logs bytes.Buffer
			testutils.UseLogHandler(t, slog.NewTextHandler(&logs, nil))
			require.Equal(t, test.want, test.send(map[string]any{"value": "a note of the person"}))
			require.Contains(t, logs.String(), "level=INFO msg=\"setting identifier")
			require.NotContains(t, logs.String(), "level=ERROR")
			require.NotContains(t, logs.String(), "a note of the person")
		})
	}
}
