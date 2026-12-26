package siteseries

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/models/nightscoutmodels"
	"github.com/grahamjenson/nighttroop/modules/sugarql"
	"nighttroop.t1d.nz/utils/testutils"
)

var now = time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)

// reading is a CGM reading, minutes before now, and status what a device said of itself then
type reading struct {
	ago    int
	mgdl   float64
	source string
}

type status struct {
	ago      int
	device   string
	battery  float64 // 0 when it did not say
	charging bool
}

func site(t *testing.T, readings []reading, statuses []status) *sitedb.Queries {
	_, _, site := testutils.NewControlDBWithSite(t)
	q := site.SiteDB.Queries()
	for i, r := range readings {
		at := now.Add(-time.Duration(r.ago) * time.Minute).UnixMilli()
		_, err := q.CreateGlucoseReading(t.Context(), sitedb.CreateGlucoseReadingParams{
			ID: fmt.Sprint("r", i), Mgdl: r.mgdl, ReadingType: "sgv", OccurredAt: at, CreatedByIdentityName: "test", CreatedByDeviceName: &r.source,
		})
		require.NoError(t, err)
	}
	for i, s := range statuses {
		params := sitedb.CreateDeviceReportParams{ID: fmt.Sprint("s", i), CreatedByDeviceName: &s.device, IsDeviceCharging: &s.charging,
			OccurredAt: now.Add(-time.Duration(s.ago) * time.Minute).UnixMilli(), CreatedByIdentityName: "test"}
		if s.battery > 0 {
			params.DeviceBatteryPercent = &s.battery
		}
		_, err := q.CreateDeviceReport(t.Context(), params)
		require.NoError(t, err)
	}
	return q
}

// What a rule answers of a site's series of the last 2 hours, and the metrics it read from the database for it
func TestARuleIsAskedOfTheSitesData(t *testing.T) {
	readings := []reading{{15, 100, "cgm"}, {10, 110, "cgm"}, {5, 120, "cgm"}, {5, 121, "phone"}, {0, 130, "cgm"}}
	statuses := []status{{50, "phone", 80, false}, {20, "phone", 15, false}, {10, "pump", 60, true}, {26 * 60, "watch", 40, false}, {30 * 60, "old", 40, false}}
	tests := []struct {
		name     string
		readings []reading
		statuses []status
		rule     string
		want     bool
		loaded   []string
	}{
		{"the newest reading", readings, statuses, "glucose = 130", true, []string{sugarql.GlucoseReading}},
		{"a reading two sources have is one reading", readings, statuses, "count(glucose_reading[20m]) = 4", true, []string{sugarql.GlucoseReading}},
		{"the change of the readings", readings, statuses, "delta(glucose[15m]) = 30", true, []string{sugarql.GlucoseReading}},
		{"two CGMs that read differently at one time are not one reading of their sum", []reading{{0, 130, "cgm"}, {0, 200, "phone"}}, nil, "glucose <= 200 and count(glucose_reading) = 1", true, []string{sugarql.GlucoseReading}},
		{"no readings", nil, statuses, "count(glucose_reading) = 0", true, []string{sugarql.GlucoseReading}},
		// The newest reading from before the series is at its start
		{"a reading 5 hours before", []reading{{300, 90, "cgm"}, {305, 95, "cgm"}}, nil, "count(glucose_reading) = 1 and last(glucose) = 90", true, []string{sugarql.GlucoseReading}},
		{"a reading 5 hours before is no reading for 20 minutes", []reading{{300, 90, "cgm"}}, nil, "count(glucose_reading) > 0 and no glucose_reading for 20m", true, []string{sugarql.GlucoseReading}},
		{"a device's newest battery", readings, statuses, `last(battery{device="phone"}) = 15`, true, []string{sugarql.Battery}},
		{"a device that charges", readings, statuses, `last(charging{device="pump"}) = 1`, true, []string{sugarql.Charging}},
		{"each status of a device", readings, statuses, `count(device_status{device="phone"}) = 2`, true, []string{sugarql.DeviceStatus}},
		// The newest status of a device in the day before the series is at its start; an older one is not in it
		{"a status 26 hours before", readings, statuses, `count(device_status{device="watch"}) = 1 and no device_status{device="watch"} for 30m`, true, []string{sugarql.DeviceStatus}},
		{"a status 30 hours before", readings, statuses, `count(device_status{device="old"}) = 0`, true, []string{sugarql.DeviceStatus}},
		{"the statuses are read once for their three metrics", readings, statuses, `last(battery{device="phone"}) < 20 and not last(charging{device="phone"}) = 1 and device_status{device="pump"} in last 15m`, true,
			[]string{sugarql.Battery, sugarql.Charging, sugarql.DeviceStatus}},
		{"readings and statuses", readings, statuses, "glucose > 100 and device_status in last 15m", true, []string{sugarql.GlucoseReading, sugarql.DeviceStatus}},
		{"the hour", readings, statuses, "hour = 12", true, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := Last(t.Context(), site(t, tt.readings, tt.statuses), 2*time.Hour, now, time.UTC)
			require.True(t, now.Add(-2*time.Hour).Equal(s.From()))
			require.True(t, now.Equal(s.To()))
			rule, err := sugarql.Parse(tt.rule)
			require.NoError(t, err)
			is, err := s.At(rule, now, nil)
			require.NoError(t, err)
			require.Equal(t, tt.want, is)
			require.Equal(t, tt.loaded, s.Loaded())
		})
	}
}

// A reading and a status from a clock that is ahead are in the series at now: neither can be of the future, and a
// rule that is asked now sees them
func TestAValueFromAClockThatIsAheadIsAtNow(t *testing.T) {
	q := site(t, []reading{{-2, 140, "cgm"}, {5, 100, "cgm"}}, []status{{-3, "phone", 15, false}, {20, "phone", 80, false}})
	s := Last(t.Context(), q, 2*time.Hour, now, time.UTC)
	for _, metric := range []string{sugarql.GlucoseReading, sugarql.DeviceStatus} {
		newest, has := s.Newest(metric)
		require.True(t, has, metric)
		require.True(t, now.Equal(newest), metric)
	}
	rule, err := sugarql.Parse(`glucose = 140 and last(battery{device="phone"}) = 15`)
	require.NoError(t, err)
	is, err := s.At(rule, now, nil)
	require.NoError(t, err)
	require.True(t, is)
}

// A reading or a status dated further ahead of now than a clock is wrong is not in the series: it is not the current
// one, and does not hide the real ones, which the series is still read back from
func TestAValueDatedWellAheadIsNotInTheSeries(t *testing.T) {
	q := site(t, []reading{{-2 * 24 * 60, 300, "cgm"}, {-2 * 60, 310, "cgm"}, {-16, 320, "cgm"}, {1, 50, "cgm"}, {6, 60, "cgm"}},
		[]status{{-2 * 60, "phone", 90, false}, {2, "phone", 15, false}})
	s := Last(t.Context(), q, 2*time.Hour, now, time.UTC)
	newest, has := s.Newest(sugarql.GlucoseReading)
	require.True(t, has)
	require.True(t, now.Add(-time.Minute).Equal(newest))
	rule, err := sugarql.Parse(`glucose = 50 and count(glucose_reading) = 2 and count(device_status{device="phone"}) = 1 and last(battery{device="phone"}) = 15`)
	require.NoError(t, err)
	is, err := s.At(rule, now, nil)
	require.NoError(t, err)
	require.True(t, is)
}

// The series of the time before an earlier time is what a rule asked then was asked of: a reading from after it is
// not in it, and is not put at its end
func TestTheSeriesBeforeAnEarlierTime(t *testing.T) {
	q := site(t, []reading{{30, 100, "cgm"}, {20, 110, "cgm"}, {10, 120, "cgm"}, {0, 130, "cgm"}}, nil)
	earlier := now.Add(-15 * time.Minute)
	s := Before(t.Context(), q, time.Hour, earlier, now, time.UTC)
	require.True(t, earlier.Add(-time.Hour).Equal(s.From()))
	require.True(t, earlier.Equal(s.To()))
	rule, err := sugarql.Parse("glucose = 110 and count(glucose_reading) = 2")
	require.NoError(t, err)
	is, err := s.At(rule, earlier, nil)
	require.NoError(t, err)
	require.True(t, is)
	// A time after now is now
	require.True(t, now.Equal(Before(t.Context(), q, time.Hour, now.Add(time.Hour), now, time.UTC).To()))
	// The newest reading before a series of a time in the past is at its start, however long ago the newest reading of
	// all is after it: the series reads the readings back from its own end
	q = site(t, []reading{{8 * 60, 90, "cgm"}, {30, 130, "cgm"}}, nil)
	earlier = now.Add(-3 * time.Hour)
	s = Before(t.Context(), q, time.Hour, earlier, now, time.UTC)
	is, err = s.At(sugarql.MustParse("count(glucose_reading) = 1 and last(glucose_reading) = 90"), earlier, nil)
	require.NoError(t, err)
	require.True(t, is)
}

// The records of a site in its series: the doses a person gave and not a loop's (automatic), the carbs, the site changes, and the
// IOB and COB a loop reported. Each is read the first time a rule asks of it.
func TestTheRecordsOfASite(t *testing.T) {
	q := site(t, nil, nil)
	ctx, ago := t.Context(), func(m int) int64 { return now.Add(-time.Duration(m) * time.Minute).UnixMilli() }
	doses := []sitedb.CreateInsulinDoseParams{
		{ID: "bolus", Dose: 4, OccurredAt: ago(30)},
		// A loop's doses are saved as automatic, whichever app sent them: Loop's bolus, and AAPS's and Trio's SMBs
		{ID: "loop", Dose: 0.3, Automatic: new(true), OccurredAt: ago(25)},
		{ID: "aaps-smb", Dose: 0.2, DoseType: new("SMB"), Automatic: new(true), OccurredAt: ago(20)},
		{ID: "trio-smb", Dose: 0.1, Automatic: new(true), OccurredAt: ago(15)},
	}
	for _, dose := range doses {
		dose.CreatedByIdentityName = "test"
		_, err := q.CreateInsulinDose(ctx, dose)
		require.NoError(t, err)
	}
	for i, carbs := range []*float64{new(45.0), new(0.0), nil} {
		_, err := q.CreateFoodIntake(ctx, sitedb.CreateFoodIntakeParams{ID: fmt.Sprint("food", i), Carbs: carbs, OccurredAt: ago(30 + i), CreatedByIdentityName: "test"})
		require.NoError(t, err)
	}
	for _, group := range []sitedb.CreateEventGroupParams{
		{ID: "smb", GroupType: string(nightscoutmodels.SMB), InsulinDoseID: new("trio-smb"), OccurredAt: ago(15)},
		{ID: "site", GroupType: string(nightscoutmodels.SiteChange), OccurredAt: ago(60)},
		{ID: "fill", GroupType: string(nightscoutmodels.CannulaFill), OccurredAt: ago(55)},
	} {
		group.CreatedByIdentityName = "test"
		_, err := q.CreateEventGroup(ctx, group)
		require.NoError(t, err)
	}
	for i, report := range []struct {
		ago      int
		iob, cob float64
	}{{130, 0.5, 0}, {10, 3.2, 40}} {
		_, err := q.CreateDeviceReport(ctx, sitedb.CreateDeviceReportParams{ID: fmt.Sprint("loop", i), OccurredAt: ago(report.ago), LoopIob: &report.iob,
			LoopCob: &report.cob, CreatedByDeviceName: new("phone"), CreatedByIdentityName: "test"})
		require.NoError(t, err)
	}
	tests := []struct {
		rule   string
		loaded []string
	}{
		{"sum(insulin[2h]) = 4 and count(insulin[2h]) = 1", []string{sugarql.Insulin}},
		{"sum(carbs[2h]) = 45 and count(carbs[2h]) = 1", []string{sugarql.Carbs}},
		{"count(site_change[2h]) = 2", []string{sugarql.SiteChange}},
		{"iob = 3.2 and cob = 40", []string{sugarql.IOB, sugarql.COB}},
		{"count(iob[2h]) = 2 and count(cob[2h]) = 2", []string{sugarql.IOB, sugarql.COB}},
	}
	for _, tt := range tests {
		t.Run(tt.rule, func(t *testing.T) {
			s := Last(ctx, q, 2*time.Hour, now, time.UTC)
			is, err := s.At(sugarql.MustParse(tt.rule), now, nil)
			require.NoError(t, err)
			require.True(t, is)
			require.Equal(t, tt.loaded, s.Loaded())
		})
	}
	given, err := GivenDoses(ctx, q, ago(120), ago(0), 100)
	require.NoError(t, err)
	require.Len(t, given, 1)
	require.Equal(t, "bolus", given[0].ID)
}

// The device statuses of a series: each status in it and, only of a device with none in it, the device's newest of
// the day before it, at its start
func TestTheDeviceStatusesOfASeries(t *testing.T) {
	q := site(t, nil, []status{
		{50, "phone", 80, false}, {20, "phone", 15, false},
		{5 * 60, "watch", 40, true}, {10 * 60, "watch", 70, false},
		{30, "pump", 60, false}, {3 * 60, "pump", 90, false},
		{26*60 + 1, "old", 40, false},
		{-3, "ahead", 30, false}, {4 * 60, "ahead", 95, false},
		{4 * 60, "deleted", 20, false}, {6 * 60, "deleted", 55, false}, {10, "deleted", 5, false},
	})
	for _, id := range []string{"s9", "s11"} {
		_, err := q.SoftDeleteDeviceReport(t.Context(), sitedb.SoftDeleteDeviceReportParams{ID: id, UpdatedByIdentityName: new("test")})
		require.NoError(t, err)
	}
	tests := []struct {
		name, rule string
		// start is whether the rule is asked at the start of the series, not at now
		start bool
	}{
		{"statuses only in the series", `count(device_status{device="phone"}) = 2 and last(battery{device="phone"}) = 15`, false},
		{"none in the series: the newest of the day before, at its start", `count(device_status{device="watch"}) = 1 and battery{device="watch"} = 40 and charging{device="watch"} = 1`, true},
		{"none in the series: it was there, and is silent", `count(device_status{device="watch"}) > 0 and no device_status{device="watch"} for 119m`, false},
		{"one in the series: none from before it", `count(device_status{device="pump"}) = 1 and battery{device="pump"} = 60`, false},
		{"one in the series: nothing at its start", `count(battery{device="pump"}) = 0`, true},
		{"last seen more than a day before the series: not there", `count(device_status{device="old"}) = 0 and count(battery{device="old"}) = 0`, false},
		{"from a clock that is ahead: at now, and none from before it", `count(device_status{device="ahead"}) = 1 and battery{device="ahead"} = 30`, false},
		{"from a clock that is ahead: nothing at the start", `count(battery{device="ahead"}) = 0`, true},
		{"a deleted status is not one, in the series or before it", `count(device_status{device="deleted"}) = 1 and battery{device="deleted"} = 55`, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := Last(t.Context(), q, 2*time.Hour, now, time.UTC)
			at := now
			if tt.start {
				at = s.From()
			}
			is, err := s.At(sugarql.MustParse(tt.rule), at, nil)
			require.NoError(t, err)
			require.True(t, is)
		})
	}
	// Of a time in the past, a status from after it is not in the series, and does not keep the one from before out
	earlier := now.Add(-40 * time.Minute)
	s := Before(t.Context(), q, 90*time.Minute, earlier, now, time.UTC)
	is, err := s.At(sugarql.MustParse(`count(device_status{device="phone"}) = 1 and battery{device="phone"} = 80 and count(device_status{device="pump"}) = 1 and count(device_status{device="ahead"}) = 1`), earlier, nil)
	require.NoError(t, err)
	require.True(t, is)
	is, err = s.At(sugarql.MustParse(`battery{device="pump"} = 90 and battery{device="ahead"} = 95`), s.From(), nil)
	require.NoError(t, err)
	require.True(t, is)
}

// The newest status before a series is looked for of at most maxDevices devices, the first by name, however many
// devices a site has
func TestTheDevicesLookedForBeforeASeries(t *testing.T) {
	var statuses []status
	for i := range maxDevices + 5 {
		statuses = append(statuses, status{5 * 60, fmt.Sprintf("device%03d", i), 50, false})
	}
	s := Last(t.Context(), site(t, nil, statuses), 2*time.Hour, now, time.UTC)
	is, err := s.At(sugarql.MustParse(`count(device_status{device="device000"}) = 1 and count(device_status{device="device099"}) = 1 and count(device_status{device="device100"}) = 0`), now, nil)
	require.NoError(t, err)
	require.True(t, is)
}
