package sitecollections

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/models/sitemodels"
)

// Each intervention has the one before it, and how long before, when that was 6 hours or less before
func TestFollow(t *testing.T) {
	type item struct {
		minute          int64
		against         string
		previous        string
		previousMinutes int64
	}
	berlin, err := time.LoadLocation("Europe/Berlin")
	require.NoError(t, err)
	month := int64(31*24*60 + 60)
	tests := []struct {
		name     string
		location *time.Location
		minutes  int64
		items    []item
	}{
		{"none", time.UTC, 1440, nil},
		{"the first has none before it", time.UTC, 1440, []item{{10, "high", "", 0}}},
		{"a low after a high", time.UTC, 1440, []item{{0, "high", "", 0}, {180, "low", "high", 180}}},
		{"a high after a low", time.UTC, 1440, []item{{0, "low", "", 0}, {45, "high", "low", 45}}},
		{"the same side", time.UTC, 1440, []item{{0, "low", "", 0}, {60, "low", "low", 60}, {90, "high", "low", 30}, {100, "high", "high", 10}}},
		{"the one before, not one before that", time.UTC, 1440, []item{{0, "high", "", 0}, {60, "low", "high", 60}, {120, "low", "low", 60}, {130, "high", "low", 10}}},
		{"6 hours before, to the minute", time.UTC, 1440, []item{{0, "high", "", 0}, {360, "low", "high", 360}, {720, "low", "low", 360}}},
		{"more than 6 hours before", time.UTC, 1440, []item{{0, "high", "", 0}, {361, "low", "", 0}, {722, "low", "", 0}, {1083, "high", "", 0}}},
		{"one more than 6 hours before, but an older one of the other side", time.UTC, 1440, []item{{0, "low", "", 0}, {10, "high", "low", 10}, {400, "low", "", 0}}},
		{"at the same time", time.UTC, 1440, []item{{0, "high", "", 0}, {0, "low", "high", 0}, {0, "low", "low", 0}}},
		// October in Berlin is an hour more than the 31 days that a series is of at most
		{"a month with a clock change", berlin, month, []item{{0, "high", "", 0}, {30, "low", "high", 30}, {90, "low", "low", 60}, {300, "high", "low", 210},
			{month - 100, "low", "", 0}, {month - 1, "low", "low", 99}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start := time.Date(2025, 10, 1, 0, 0, 0, 0, tt.location)
			var interventions []*sitemodels.ReviewItem
			for _, item := range tt.items {
				interventions = append(interventions, &sitemodels.ReviewItem{OccurredAt: start.UnixMilli() + item.minute*60_000, Intervention: &item.against})
			}
			require.NoError(t, follow(interventions, start, start.Add(time.Duration(tt.minutes)*time.Minute), tt.location))
			for n, item := range tt.items {
				if item.previous == "" {
					require.Nil(t, interventions[n].Previous, n)
					require.Nil(t, interventions[n].PreviousMinutes, n)
					continue
				}
				require.Equal(t, &item.previous, interventions[n].Previous, n)
				require.Equal(t, &item.previousMinutes, interventions[n].PreviousMinutes, n)
			}
		})
	}
}
