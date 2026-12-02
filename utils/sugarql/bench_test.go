package sugarql

import (
	"testing"
	"time"
)

// An alarm's check: every alarm rule of glucose asked at the newest reading of 3 hours of readings
func BenchmarkAlarmCheck(b *testing.B) {
	vars := Vars{"urgent_low": 54, "low": 70, "low_minutes": 15, "high": 180, "high_minutes": 30, "urgent_high": 250,
		"rise": 30, "rise_minutes": 15, "drop": 30, "drop_minutes": 15, "predict_minutes": 30, "no_data_minutes": 20}
	s := New(noon.Add(-3*time.Hour), noon, noon, time.UTC)
	for at := s.From(); !at.After(noon); at = at.Add(5 * time.Minute) {
		s.Add(GlucoseReading, at, 100)
	}
	newest, _ := s.Newest(Glucose)
	for b.Loop() {
		for _, rule := range AlarmRules[:8] {
			isAt(b, s, rule.Query, newest, vars)
		}
	}
}

// A report's replay: a rule with a window, and a sequence, over every minute of 31 days of readings each 5 minutes
// with carbs and a dose each 4 hours
func BenchmarkReplay31Days(b *testing.B) {
	s := New(noon.AddDate(0, 0, -31), noon, noon, time.UTC)
	for at := s.From(); at.Before(noon); at = at.Add(5 * time.Minute) {
		s.Add(GlucoseReading, at, float64(80+at.Minute()))
	}
	for at := s.From(); at.Before(noon); at = at.Add(4 * time.Hour) {
		s.Add(Insulin, at, 3)
		s.Add(Carbs, at.Add(10*time.Minute), 40)
	}
	window, sequence := mustParse(b, "glucose > 100 for 30m"), mustParse(b, "insulin then carbs within 30m")
	for b.Loop() {
		if _, err := s.Periods(window, nil); err != nil {
			b.Fatal(err)
		}
		matchesOf(b, s, sequence, nil)
	}
}

// A reminder's check: whether an event was in the last 10 days, and a state that stands a day, in a series of 14 days
func BenchmarkLongWindowAndHold(b *testing.B) {
	s := New(noon.AddDate(0, 0, -14), noon, noon, time.UTC)
	s.Add(SiteChange, noon.AddDate(0, 0, -11), 1)
	s.Set(Basal, noon.Add(-20*time.Hour), 0.8)
	reminder, rate := mustParse(b, "no site_change for 10d"), mustParse(b, "basal < 1")
	for b.Loop() {
		isAt(b, s, reminder, noon, nil)
		isAt(b, s, rate, noon, nil)
	}
}
