package nighttroop_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/clients/nighttroop"
	"nighttroop.t1d.nz/utils/config"
)

// The served schema has only the public API, /api/..., and puts each endpoint's server on the serving server's host:
// the public host, or a site's Nightscout host, with the site's ID left for the reader
func TestOpenAPIOn(t *testing.T) {
	type schema struct {
		Servers []struct{ URL string }
		Paths   map[string]struct{ Servers []struct{ URL string } }
	}
	tests := []struct {
		name               string
		config             config.ServerConfig
		public, nightscout string
	}{
		{"staging", config.ServerConfig{HostName: "staging.nighttroop.nz", HostProtocol: "https", HostPort: 3000},
			"https://staging.nighttroop.nz", "https://{site_id}.ns.staging.nighttroop.nz"},
		{"development", config.ServerConfig{HostName: "localhost", HostProtocol: "http", HostPort: 3000},
			"http://localhost:3000", "http://{site_id}.ns.localhost:3000"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			served := nighttroop.OpenAPIOn(tt.config.LinkURL)
			require.NotContains(t, string(served), nighttroop.SchemaHost)
			var s schema
			require.NoError(t, json.Unmarshal(served, &s))

			require.Equal(t, tt.nightscout, s.Servers[0].URL)
			require.Equal(t, tt.public, s.Paths["/api/v1/site"].Servers[0].URL)
			for path, item := range s.Paths {
				// The public API is /api/...: Nighttroop's own v1 on the public host, and the Nightscout API
				require.True(t, strings.HasPrefix(path, "/api/"), "%s is private, so it is not in the public schema", path)
				if path != "/api/v1/site" {
					require.Len(t, item.Servers, 1, path)
					require.Equal(t, tt.nightscout, item.Servers[0].URL, path)
				}
			}
		})
	}
}
