package buckets

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A series is timed by a reading: the reading is in the middle of its 1 minute bucket, never at the edge of one
func TestSeriesIsTimedByAReading(t *testing.T) {
	s := series(noon)
	bucket := s.Index(noon)
	require.Equal(t, noon.Add(-30*time.Second), s.Time(bucket))
	tests := []struct {
		name    string
		from    time.Duration
		want    int // buckets from noon's
		outside bool
	}{
		{"the reading", 0, 0, false},
		{"20 seconds after", 20 * time.Second, 0, false},
		{"20 seconds before", -20 * time.Second, 0, false},
		{"40 seconds after", 40 * time.Second, 1, false},
		{"40 seconds before", -40 * time.Second, -1, false},
		{"5 minutes after", 5 * time.Minute, 5, false},
		{"an hour before", -time.Hour, -60, false},
		{"before the series", -7 * time.Hour, 0, true},
		{"after the series", 2 * time.Hour, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			want := bucket + tt.want
			if tt.outside {
				want = -1
			}
			require.Equal(t, want, s.Index(noon.Add(tt.from)))
		})
	}
}

// A series has the buckets from a time to another, never more than MaxBuckets, the newest kept
func TestSeriesLength(t *testing.T) {
	tests := []struct {
		name     string
		from, to time.Time
		want     int
		oldest   time.Time
	}{
		{"an hour", noon.Add(-time.Hour), noon, 61, noon.Add(-time.Hour - 30*time.Second)},
		{"6 hours before and 1 after", noon.Add(-6 * time.Hour), noon.Add(time.Hour), 421, noon.Add(-6*time.Hour - 30*time.Second)},
		{"a year is cut to 31 days", noon.AddDate(-1, 0, 0), noon, MaxBuckets, noon.Add(30*time.Second - MaxBuckets*time.Minute)},
		{"an end before its start is no buckets", noon, noon.Add(-time.Hour), 0, noon.Add(-30 * time.Second)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := New(tt.from, tt.to, noon, time.UTC)
			require.Equal(t, tt.want, s.Len())
			require.Equal(t, tt.oldest, s.From())
			require.Equal(t, s.Time(s.Len()), s.To())
		})
	}
}

// The newest bucket that has its own value of a metric, of any labels
func TestNewest(t *testing.T) {
	tests := []struct {
		fixture, metric string
		minute          int
		has             bool
	}{
		{"rising", Glucose, 0, true},
		{"rising", Insulin, 40, true},
		{"rising", COB, 0, false},
		{"devices", Battery, 0, true},
		{"day", Glucose, 420, true},
		{"empty", Glucose, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.fixture+"/"+tt.metric, func(t *testing.T) {
			s := fixtures[tt.fixture]()
			newest, ok := s.Newest(tt.metric)
			require.Equal(t, tt.has, ok)
			if tt.has {
				require.Equal(t, at(s, tt.minute), newest)
			}
		})
	}
}

// The values a label has in a series, as each device
func TestLabelValues(t *testing.T) {
	tests := []struct {
		fixture, label string
		want           []string
	}{
		{"devices", "device", []string{"phone", "pump"}},
		{"devices", "site", nil},
		{"day", "reason", []string{"high", "low"}},
		{"rising", "device", nil},
	}
	for _, tt := range tests {
		t.Run(tt.fixture+"/"+tt.label, func(t *testing.T) {
			require.Equal(t, tt.want, fixtures[tt.fixture]().Values(tt.label))
		})
	}
}
