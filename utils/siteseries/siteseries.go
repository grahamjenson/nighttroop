// Package siteseries is a site's data as the one series its rules are asked of (utils/sugarql): how each metric is
// read from the site's database. A metric is read the first time a rule asks of it, and never if none does, so a
// check reads only what its rules need.
package siteseries

import (
	"context"
	"time"

	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils/glucose"
	"nighttroop.t1d.nz/utils/sugarql"
)

const (
	// statusLookback is how long before a series a device's newest status is looked for
	statusLookback = 24 * time.Hour
	// each is the least time between the values a metric is read with, only to cap how many are read
	each = 4 * time.Second
)

// Last is a site's series of the length of time before now, with the hours of location. All of it is in the past: a
// glucose reading or a device status with a time after now, from a clock that is ahead, is at now, as neither can be
// of the future.
//
// Glucose readings are the CGM's, cleaned as the summary's are: the same glucose from more than one source is one
// reading. Device statuses are each device's, with the label device, and its battery and whether it charges.
//
// The newest reading, and the newest status of a device in the day before, are at the start of the series when
// they are from before it, so a rule knows there was one: "no glucose_reading for 20m" is not true of a site that
// never had a reading.
func Last(ctx context.Context, q *sitedb.Queries, length time.Duration, now time.Time, location *time.Location) *sugarql.Series {
	return Before(ctx, q, length, now, now, location)
}

// Before is a site's series of the length of time before a time that is now or earlier, as Last is of the time before
// now: what a rule that was asked at that time was asked of. A value from after the time is not in it.
func Before(ctx context.Context, q *sitedb.Queries, length time.Duration, end, now time.Time, location *time.Location) *sugarql.Series {
	if end.After(now) {
		end = now
	}
	s := sugarql.New(end.Add(-length), end, location)
	// The readings are read back from the newest there is, which can be as late as now
	length = now.Sub(s.From())
	limit := int64(length / each)
	// past is a time, or now for one that is after it
	past := func(ms int64) time.Time {
		if at := time.UnixMilli(ms); at.Before(now) {
			return at
		}
		return now
	}
	s.Load(sugarql.GlucoseReading, func(s *sugarql.Series) error {
		rows, err := q.AlarmGlucoseReadings(ctx, sitedb.AlarmGlucoseReadingsParams{Minutes: int64(length / time.Minute), Limit: limit})
		for i, clean := range glucose.CleanReadings(rows) {
			// Set, not Add: two readings at one time are not one reading of their sum
			if at := past(clean.Row.OccurredAt); !at.Before(s.From()) {
				s.Set(sugarql.GlucoseReading, at, clean.Row.Mgdl)
			} else if i == 0 {
				s.Set(sugarql.GlucoseReading, s.From(), clean.Row.Mgdl)
			}
		}
		return err
	})
	// The three metrics of a device's statuses are read together, by whichever is asked of first
	read := false
	statuses := func(s *sugarql.Series) error {
		if read {
			return nil
		}
		read = true
		rows, err := q.DeviceStatusesSince(ctx, sitedb.DeviceStatusesSinceParams{Since: s.From().Add(-statusLookback).UnixMilli(), Limit: limit})
		seen := map[string]bool{}
		for _, row := range rows {
			device, at := *row.CreatedByDeviceName, past(row.OccurredAt)
			if at.Before(s.From()) {
				if seen[device] {
					continue
				}
				at = s.From()
			}
			seen[device] = true
			s.Add(sugarql.DeviceStatus, at, 1, "device", device)
			if row.DeviceBatteryPercent != nil {
				s.Set(sugarql.Battery, at, *row.DeviceBatteryPercent, "device", device)
			}
			charging := 0.0
			if row.IsDeviceCharging != nil && *row.IsDeviceCharging {
				charging = 1
			}
			s.Set(sugarql.Charging, at, charging, "device", device)
		}
		return err
	}
	for _, metric := range []string{sugarql.DeviceStatus, sugarql.Battery, sugarql.Charging} {
		s.Load(metric, statuses)
	}
	return s
}
