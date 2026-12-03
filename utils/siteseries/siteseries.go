// Package siteseries is a site's data as the one series its rules are asked of (utils/sugarql): how each metric is
// read from the site's database. A metric is read the first time a rule asks of it, and never if none does, so a
// check reads only what its rules need.
package siteseries

import (
	"context"
	"math"
	"strings"
	"time"

	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/models/nightscoutmodels"
	"nighttroop.t1d.nz/utils/glucose"
	"nighttroop.t1d.nz/utils/sugarql"
)

const (
	// statusLookback is how long before a series a device's newest status is looked for
	statusLookback = 24 * time.Hour
	// maxDevices is how many devices' newest statuses before a series are looked for at most, the first by name
	maxDevices = 100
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
// Insulin is the doses a person gave, not a loop's own (GivenDoses), and carbs the food with carbs. Site changes are
// the site changes and cannula fills. IOB and COB are what a loop reported.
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
	// The readings are read back from the newest there is at the end, which is as late as now when the end is now,
	// as a clock can be ahead
	length, last := end.Sub(s.From()), end.UnixMilli()
	if !end.Before(now) {
		last = math.MaxInt64
	}
	limit := int64(now.Sub(s.From()) / each)
	// past is a time, or now for one that is after it
	past := func(ms int64) time.Time {
		if at := time.UnixMilli(ms); at.Before(now) {
			return at
		}
		return now
	}
	s.Load(sugarql.GlucoseReading, func(s *sugarql.Series) error {
		rows, err := q.CGMReadingsBefore(ctx, sitedb.CGMReadingsBeforeParams{End: last, Minutes: int64(length / time.Minute), Limit: limit})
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
		// The statuses of the series and, of a device with none in it, its newest of the day before, which is at its start
		rows, err := q.DeviceStatusesSince(ctx, sitedb.DeviceStatusesSinceParams{Since: s.From().UnixMilli(), Until: last,
			Earliest: s.From().Add(-statusLookback).UnixMilli(), Devices: maxDevices, Limit: limit})
		for _, row := range rows {
			device, at := *row.CreatedByDeviceName, past(row.OccurredAt)
			if at.Before(s.From()) {
				at = s.From()
			}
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
	from, to := s.From().UnixMilli(), s.To().UnixMilli()
	s.Load(sugarql.Insulin, func(s *sugarql.Series) error {
		doses, err := GivenDoses(ctx, q, from, to, limit)
		for _, dose := range doses {
			s.Add(sugarql.Insulin, past(dose.OccurredAt), dose.Dose)
		}
		return err
	})
	s.Load(sugarql.Carbs, func(s *sugarql.Series) error {
		food, err := q.SearchFoodIntakes(ctx, sitedb.SearchFoodIntakesParams{DateGTE: &from, DateLTE: &to, IncludeDeleted: new(false), Limit: limit})
		for _, intake := range food {
			if intake.Carbs != nil && *intake.Carbs > 0 {
				s.Add(sugarql.Carbs, past(intake.OccurredAt), *intake.Carbs)
			}
		}
		return err
	})
	s.Load(sugarql.SiteChange, func(s *sugarql.Series) error {
		for _, changed := range []nightscoutmodels.TreatmentEventType{nightscoutmodels.SiteChange, nightscoutmodels.CannulaFill} {
			groups, err := q.GetEventGroupOfTypeWithoutJoins(ctx, sitedb.GetEventGroupOfTypeWithoutJoinsParams{GroupType: string(changed), Limit: limit})
			if err != nil {
				return err
			}
			for _, group := range groups {
				s.Add(sugarql.SiteChange, past(group.OccurredAt), 1)
			}
		}
		return nil
	})
	// IOB and COB are of the same reports, read together by whichever is asked of first. A report from a hold
	// before the series is what they are at its start.
	reported := false
	reports := func(s *sugarql.Series) error {
		if reported {
			return nil
		}
		reported = true
		rows, err := q.DeviceReportsLoopBetween(ctx, sitedb.DeviceReportsLoopBetweenParams{Start: from - sugarql.Hold.Milliseconds(), End: to, Limit: limit})
		for _, row := range rows {
			at := past(row.OccurredAt)
			if at.Before(s.From()) {
				at = s.From()
			}
			if row.LoopIob != nil {
				s.Set(sugarql.IOB, at, *row.LoopIob)
			}
			if row.LoopCob != nil {
				s.Set(sugarql.COB, at, *row.LoopCob)
			}
		}
		return err
	}
	s.Load(sugarql.IOB, reports)
	s.Load(sugarql.COB, reports)
	return s
}

// GivenDoses are the doses from a time to another, in milliseconds, that a person gave, not a loop, the newest first,
// at most limit of them read
func GivenDoses(ctx context.Context, q *sitedb.Queries, from, to, limit int64) ([]*sitedb.InsulinDose, error) {
	doses, err := q.SearchInsulinDoses(ctx, sitedb.SearchInsulinDosesParams{DateGTE: &from, DateLTE: &to, IncludeDeleted: new(false), Limit: limit})
	if err != nil {
		return nil, err
	}
	groups, err := q.GetEventGroupOfTypeWithoutJoins(ctx, sitedb.GetEventGroupOfTypeWithoutJoinsParams{GroupType: string(nightscoutmodels.SMB), Limit: limit})
	if err != nil {
		return nil, err
	}
	smbs := map[string]bool{}
	for _, group := range groups {
		if group.InsulinDoseID != nil {
			smbs[*group.InsulinDoseID] = true
		}
	}
	given := doses[:0]
	for _, dose := range doses {
		if !byLoop(dose, smbs) {
			given = append(given, dose)
		}
	}
	return given, nil
}

// byLoop is whether a loop gave a dose, not a person: Loop's are sent as automatic, AAPS's with the type SMB, and
// Trio's and iAPS's as an SMB treatment, which smbs has the doses of
func byLoop(dose *sitedb.InsulinDose, smbs map[string]bool) bool {
	return smbs[dose.ID] || (dose.DoseType != nil && strings.EqualFold(*dose.DoseType, "SMB")) || (dose.Automatic != nil && *dose.Automatic)
}
