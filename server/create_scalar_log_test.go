package server

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/utils/aslog"
	"nighttroop.t1d.nz/utils/testutils"
)

// A Nightscout v1 create whose body is not a document or an array of them, as a string or a number, is refused (400),
// and its log says only what kind of value was sent, never the value: it is the person's data, and as long as a body
// can be
func TestAV1CreateOfAValueThatIsNoDocumentIsLoggedWithoutIt(t *testing.T) {
	config, controlDB, site := testutils.NewControlDBWithSite(t)
	handler := GetMainHandler(controlDB, config)
	buffer, before := &aslog.Buffer{Full: make(chan struct{}, 1)}, slog.Default()
	slog.SetDefault(slog.New(aslog.ContextHandler{Handler: aslog.BufferHandler{Buffer: buffer}}))
	t.Cleanup(func() { slog.SetDefault(before) })

	for _, sent := range []struct{ body, marker, kind string }{
		{`"a note of the person 4f9c2e71"`, "4f9c2e71", "string"},
		{`"` + strings.Repeat("a", 5000) + `"`, strings.Repeat("a", 100), "string"},
		{`730118264`, "730118264", "json.Number"},
	} {
		for _, collection := range []string{"treatments", "entries", "devicestatus"} {
			buffer.Take()
			r := httptest.NewRequest(http.MethodPost, "http://"+site.SiteDB.Subdomain+".ns.localhost/api/v1/"+collection+"?token="+site.PwdNSToken, strings.NewReader(sent.body))
			r.Header.Set("Content-Type", "application/json")
			r.RemoteAddr = "127.0.0.1:1234"
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			require.Equal(t, http.StatusBadRequest, w.Code, collection)
			records, _ := buffer.Take()
			said := false
			for _, record := range records {
				require.NotContains(t, record.Message+record.Attributes, sent.marker, collection)
				said = said || (record.Message == "Collection Create JSON type error" && strings.Contains(record.Attributes, sent.kind))
			}
			require.True(t, said, "%s: the log says a %s was sent", collection, sent.kind)
		}
	}
}
