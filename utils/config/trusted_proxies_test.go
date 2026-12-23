package config

import (
	"net/netip"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

// The domains of the Nighttroop servers are lower case, with no space and no dot at either end
func TestParseDomains(t *testing.T) {
	if got := ParseDomains(" ntr.nz, Nighttroop.NZ. ,, .example.org"); !slices.Equal(got, []string{"ntr.nz", "nighttroop.nz", "example.org"}) {
		t.Fatalf("got %v", got)
	}
	if got := ParseDomains(""); len(got) != 0 {
		t.Fatalf("an empty list refuses no domain, got %v", got)
	}
}

func TestParseTrustedProxies(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    []string
		wantErr bool
	}{
		{name: "the default loopback", raw: "127.0.0.1,::1", want: []string{"127.0.0.1/32", "::1/128"}},
		{name: "a private network range", raw: "172.30.0.0/24", want: []string{"172.30.0.0/24"}},
		{name: "a range is masked to its network", raw: "172.30.0.9/24", want: []string{"172.30.0.0/24"}},
		{name: "spaces and empty entries", raw: " 172.30.0.2 , ,::1", want: []string{"172.30.0.2/32", "::1/128"}},
		{name: "none", raw: "", want: []string{}},
		{name: "a hostname is refused", raw: "proxy", wantErr: true},
		{name: "a bad range is refused", raw: "172.30.0.0/99", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseTrustedProxies(tt.raw)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			want := []netip.Prefix{}
			for _, w := range tt.want {
				want = append(want, netip.MustParsePrefix(w))
			}
			require.Equal(t, want, got)
		})
	}
}
