package alarms

import (
	"math"
	"testing"
	"time"

	"github.com/grahamjenson/nighttroop/modules/sugarql"
	"nighttroop.t1d.nz/utils/settings"
)

// benchSeries is a series of readings every 5 minutes, which wander through the range, and a phone's status every 5
func benchSeries(length time.Duration) (*sugarql.Series, time.Time) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	s := sugarql.New(now.Add(-length), now, time.UTC)
	for at := now.Add(-length); !at.After(now); at = at.Add(5 * time.Minute) {
		minutes := at.Sub(now).Minutes()
		s.Set(sugarql.GlucoseReading, at, 130+90*math.Sin(minutes/97)+20*math.Sin(minutes/13))
		s.Add(sugarql.DeviceStatus, at, 1, "device", "phone")
		s.Set(sugarql.Battery, at, 50+45*math.Sin(minutes/300), "device", "phone")
		s.Set(sugarql.Charging, at, 0, "device", "phone")
	}
	return s, now
}

func benchAlarms() []Alarm {
	v := settings.DefaultValues()
	v.Alarms.DeviceBatteryLow.Device = "phone"
	return Every(v)
}

// BenchmarkCheck is what the checker asks each time: whether each alarm is active now, of a series of its hours
func BenchmarkCheck(b *testing.B) {
	s, now := benchSeries(2 * settings.MaxAlarmMinutes * time.Minute)
	every := benchAlarms()
	b.ReportAllocs()
	for b.Loop() {
		for _, alarm := range every {
			if _, err := IsActive(alarm, s, now.UnixMilli()); err != nil {
				b.Fatal(err)
			}
		}
	}
}

// BenchmarkPeriods is what the summary asks: when each alarm's condition was true, of 6 hours and of a week
func BenchmarkPeriods(b *testing.B) {
	for name, length := range map[string]time.Duration{"6h": 6 * time.Hour, "week": 7 * 24 * time.Hour} {
		b.Run(name, func(b *testing.B) {
			s, _ := benchSeries(length)
			every := benchAlarms()
			b.ReportAllocs()
			for b.Loop() {
				for _, alarm := range every {
					if _, err := s.Periods(alarm.Rule(), alarm.Vars()); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}
