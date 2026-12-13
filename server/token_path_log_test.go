package server

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/utils/aslog"
	"nighttroop.t1d.nz/utils/testutils"
)

// A Nightscout authorization request ends in its token. One that no route takes, as a HEAD or POST of it, one with a
// slash after it, or one on API v1, is refused, and its request log has neither the token in its path nor in the rest
// of the path its router matched. The request the route takes is logged without it too.
func TestRequestLogLeavesOutTheTokenOfAnAuthorizationRequestNoRouteTakes(t *testing.T) {
	config, controlDB, site := testutils.NewControlDBWithSite(t)
	handler := GetMainHandler(controlDB, config)
	buffer, before := &aslog.Buffer{Full: make(chan struct{}, 1)}, slog.Default()
	slog.SetDefault(slog.New(aslog.ContextHandler{Handler: aslog.BufferHandler{Buffer: buffer}}))
	t.Cleanup(func() { slog.SetDefault(before) })

	token, host := site.ReadOnlyNSToken, "http://"+site.SiteDB.Subdomain+".ns.localhost"
	for _, request := range []struct {
		method, path string
		status       int
	}{
		{http.MethodGet, "/api/v2/authorization/request/" + token, http.StatusOK},
		{http.MethodGet, "/api/v2/authorization/request/token=" + token, http.StatusOK},
		{http.MethodHead, "/api/v2/authorization/request/" + token, http.StatusUnauthorized},
		{http.MethodPost, "/api/v2/authorization/request/" + token, http.StatusUnauthorized},
		{http.MethodGet, "/api/v2/authorization/request/" + token + "/", http.StatusUnauthorized},
		{http.MethodGet, "/api/v2/authorization/request/token=" + token + "/x", http.StatusUnauthorized},
		{http.MethodGet, "/api/v1/authorization/request/" + token, http.StatusUnauthorized},
		{http.MethodHead, "/api/v3/authorization/request/" + token, http.StatusUnauthorized},
	} {
		buffer.Take()
		r := httptest.NewRequest(request.method, host+request.path, nil)
		r.RemoteAddr = "127.0.0.1:1234"
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		require.Equal(t, request.status, w.Code, "%s %s", request.method, request.path)
		records, _ := buffer.Take()
		logged := false
		for _, record := range records {
			require.NotContains(t, record.Message+record.Attributes, token, "%s %s", request.method, request.path)
			logged = logged || record.Message == fmt.Sprintf("%d: %s", request.status, http.StatusText(request.status))
		}
		require.True(t, logged, "%s %s has a request log", request.method, request.path)
	}
	// Nor do the logs that sum the refused requests of a minute
	aslog.RefusedRequests.Flush(t.Context())
	records, _ := buffer.Take()
	require.NotEmpty(t, records)
	for _, record := range records {
		require.NotContains(t, record.Message+record.Attributes, token)
	}
}
