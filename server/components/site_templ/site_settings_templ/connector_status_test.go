package site_settings_templ

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/models/sitemodels"
)

// A sync each 5 minutes pulls in one reading, so a connector's status counts 1 record, not "1 records", for its last
// sync and for its last backfill
func TestConnectorStatusCountsOneRecord(t *testing.T) {
	for _, test := range []struct {
		records int64
		want    string
	}{
		{0, "0 records"},
		{1, "1 record"},
		{2, "2 records"},
		{288, "288 records"},
	} {
		var buf bytes.Buffer
		connector := &sitemodels.Connector{Enabled: true, LastSyncRecords: &test.records, TotalBackfills: 1,
			LastBackfillRecords: &test.records, LastBackfillDuration: new(int64(2))}
		require.NoError(t, ConnectorStatus(connector, "dexcom").Render(t.Context(), &buf))
		require.Contains(t, buf.String(), fmt.Sprintf(`id="site--settings--dexcom-connector--status--last-records" class="text-gray-900">%s</dd>`, test.want))
		require.Contains(t, buf.String(), fmt.Sprintf(`, %s in 2 ms`, test.want))
	}
}
