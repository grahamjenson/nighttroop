package mail

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// An address is one email address as typed, of at most 254 characters
func TestAddress(t *testing.T) {
	for email, valid := range map[string]bool{
		"sam@example.com":                   true,
		strings.Repeat("a", 248) + "@x.com": true,
		strings.Repeat("a", 249) + "@x.com": false,
		"":                                  false,
		"sam":                               false,
		"Sam <sam@example.com>":             false,
		"sam@example.com, pat@example.com":  false,
	} {
		require.Equal(t, valid, Address(email), email)
	}
}
