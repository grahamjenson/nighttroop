package sugarql

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A series is of the time from a time to another, both of it, never more than MaxRange, the newest kept: a value
// outside it is not kept, and a rule asked outside it is unknown
func TestSeriesIsOfATime(t *testing.T) {
	tests := []struct {
		name     string
		from, to time.Time
		oldest   time.Time
		at       time.Time
		want     Truth
	}{
		{"its start", noon.Add(-time.Hour), noon, noon.Add(-time.Hour), noon.Add(-time.Hour), True},
		{"its end", noon.Add(-time.Hour), noon, noon.Add(-time.Hour), noon, True},
		{"a second in it", noon.Add(-time.Hour), noon, noon.Add(-time.Hour), noon.Add(-30*time.Minute - 17*time.Second), True},
		{"a millisecond before it", noon.Add(-time.Hour), noon, noon.Add(-time.Hour), noon.Add(-time.Hour - time.Millisecond), Unknown},
		{"a millisecond after it", noon.Add(-time.Hour), noon, noon.Add(-time.Hour), noon.Add(time.Millisecond), Unknown},
		{"a year is cut to 31 days", noon.AddDate(-1, 0, 0), noon, noon.Add(-MaxRange), noon.Add(-MaxRange), True},
		{"before the cut", noon.AddDate(-1, 0, 0), noon, noon.Add(-MaxRange), noon.Add(-MaxRange - time.Second), Unknown},
		{"an end before its start has no time", noon, noon.Add(-time.Hour), noon, noon.Add(-30 * time.Minute), Unknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := New(tt.from, tt.to, time.UTC)
			require.True(t, tt.oldest.Equal(s.From()))
			require.True(t, tt.to.Equal(s.To()))
			s.Add(Carbs, tt.at, 15)
			answer, err := s.Ask(mustParse(t, "carbs"), tt.at, nil)
			require.NoError(t, err)
			require.Equal(t, tt.want, answer.Truth)
			if tt.want == Unknown {
				require.Empty(t, s.tracks)
			}
		})
	}
}

// A value is at its own time, to the millisecond: an event is at that time and no other, and a state is from that
// time for its hold
func TestValuesAreAtTheirOwnTime(t *testing.T) {
	second := 17 * time.Second
	tests := []struct {
		name string
		rule string
		from time.Duration // from the value's time
		want bool
	}{
		{"an event at its time", "carbs", 0, true},
		{"a millisecond before", "carbs", -time.Millisecond, false},
		{"a millisecond after", "carbs", time.Millisecond, false},
		{"20 seconds after, in the last minute", "carbs in last 1m", 20 * time.Second, true},
		{"61 seconds after, in the last minute", "carbs in last 1m", 61 * time.Second, false},
		{"a minute after to the millisecond", "carbs in last 1m", time.Minute, true},
		{"a state at its time", "iob = 2", 0, true},
		{"a state a millisecond before", "iob", -time.Millisecond, false},
		{"a state at the end of its hold", "iob = 2", Hold, true},
		{"a state a millisecond after its hold", "iob", Hold + time.Millisecond, false},
		{"a range has both its ends", "count_over_time(carbs[10m]) = 1", 10 * time.Minute, true},
		{"a millisecond after a range", "count_over_time(carbs[10m]) = 0", 10*time.Minute + time.Millisecond, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := series(noon)
			s.Add(Carbs, noon.Add(second), 15)
			s.Set(IOB, noon.Add(second), 2)
			require.Equal(t, tt.want, isAt(t, s, mustParse(t, tt.rule), noon.Add(second+tt.from), nil))
		})
	}
}

// The time of the newest value of a metric, of any labels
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

// A series' values can be written in any order: events of one time are added, and of a state's values at one time
// the last written is kept
func TestValuesAreWrittenInAnyOrder(t *testing.T) {
	tests := []struct {
		name   string
		points []point // in the order they are written
		rule   string
		minute int
		want   bool
	}{
		{"events of a time are added", []point{{Carbs, 0, 12, nil}, {Carbs, 0, 8, nil}}, "carbs = 20", 0, true},
		{"written newest first", []point{{Carbs, 10, 5, nil}, {Carbs, 0, 12, nil}, {Carbs, -10, 7, nil}}, "sum_over_time(carbs[20m]) = 24", 10, true},
		{"added after a read", []point{{Carbs, 0, 12, nil}}, "carbs = 12", 0, true},
		{"a state's last written value of a time", []point{{IOB, 0, 2, nil}, {IOB, 0, 3, nil}}, "iob = 3", 0, true},
		{"a state written newest first", []point{{IOB, 0, 3, nil}, {IOB, -10, 1, nil}}, "iob = 3", 5, true},
		{"the older value before the newer one", []point{{IOB, 0, 3, nil}, {IOB, -10, 1, nil}}, "iob = 1", -1, true},
		{"readings written newest first", []point{{Glucose, 0, 120, nil}, {Glucose, -5, 110, nil}, {Glucose, -10, 100, nil}}, "delta(glucose[10m]) = 20", 0, true},
		// A window 10 days long, as a reminder asks: one event in it, found without asking of each minute
		{"an event 9 days before", []point{{SiteChange, -9 * 1440, 1, nil}}, "no site_change for 10d", 0, false},
		{"an event 11 days before", []point{{SiteChange, -11 * 1440, 1, nil}}, "no site_change for 10d", 0, true},
		{"an event 11 days before, in 12 days", []point{{SiteChange, -11 * 1440, 1, nil}}, "site_change in last 12d", 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := New(noon.AddDate(0, 0, -14), noon.Add(time.Hour), time.UTC)
			fill(s, tt.points[:1]...)
			isAt(t, s, mustParse(t, tt.rule), noon, nil) // a read between writes
			fill(s, tt.points[1:]...)
			require.Equal(t, tt.want, isAt(t, s, mustParse(t, tt.rule), noon.Add(minutes(tt.minute)), nil))
		})
	}
}

// A series is asked as another schema says its metrics are, of the same values: glucose that stands 15 minutes, or
// for as long as an alarm's does
func TestASeriesAsAnotherSchema(t *testing.T) {
	long := Schema{Glucose: {Kind: State, Type: "glucose", Of: GlucoseReading, Hold: 3 * time.Hour}, GlucoseReading: Catalog[GlucoseReading]}
	tests := []struct {
		name   string
		schema Schema
		minute int
		want   Truth
	}{
		{"the catalog's, 15 minutes after the newest reading", Catalog, 15, True},
		{"the catalog's, 16 minutes after", Catalog, 16, Unknown},
		{"another, 16 minutes after", long, 16, True},
		{"another, 3 hours after", long, 180, True},
		{"another, after its hold", long, 181, Unknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := New(noon.Add(-time.Hour), noon.Add(4*time.Hour), time.UTC)
			s.Add(GlucoseReading, noon, 155)
			answer, err := s.As(tt.schema).Ask(mustParse(t, "glucose = 155"), noon.Add(minutes(tt.minute)), nil)
			require.NoError(t, err)
			require.Equal(t, tt.want, answer.Truth)
			require.Equal(t, s.Schema[Glucose], Catalog[Glucose])
		})
	}
}
