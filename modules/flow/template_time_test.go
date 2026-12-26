package flow

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// {{ time N }} is in UTC on every machine. In the machine's time zone it had that zone's offset, which the server
// reads as the record's own (its utcOffset), and whose "+" is a space in a query, so the API tests passed only on a
// machine in UTC, as CI is; run as if in New Zealand to show it
func TestTemplateTimeIsInUTCOnAnyMachine(t *testing.T) {
	local := time.Local
	time.Local = time.FixedZone("NZDT", 13*60*60)
	t.Cleanup(func() { time.Local = local })

	rendered, err := Render("{{ time 60 }}", map[string]any{})
	require.NoError(t, err)
	require.True(t, strings.HasSuffix(rendered, "Z"), "%s has an offset", rendered)
	at, err := time.Parse(time.RFC3339, rendered)
	require.NoError(t, err)
	require.WithinDuration(t, time.Now().Add(-time.Hour), at, time.Minute)
}
