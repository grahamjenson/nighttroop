package siteseries

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/settings"
	"nighttroop.t1d.nz/utils/testutils"
)

// A check of a site's alarms, as the checker does one: the series of the last 4 hours and each turned-on alarm's
// rule asked of it. The site has a week of readings and of two devices' statuses, each with a loop's status, every
// 5 minutes. With the device battery alarm the check reads the device statuses too.
func BenchmarkACheckOfASitesAlarms(b *testing.B) {
	_, _, site := testutils.NewControlDBWithSite(b)
	q, ctx := site.SiteDB.Queries(), b.Context()
	loop := `{"reason":"` + strings.Repeat("x", 2000) + `"}`
	for i := range 7 * 24 * 12 {
		at := now.Add(-time.Duration(i) * 5 * time.Minute).UnixMilli()
		if _, err := q.CreateGlucoseReading(ctx, sitedb.CreateGlucoseReadingParams{ID: fmt.Sprint("r", i), Mgdl: float64(100 + i%50),
			ReadingType: "sgv", OccurredAt: at, CreatedByIdentityName: "test", CreatedByDeviceName: new("cgm")}); err != nil {
			b.Fatal(err)
		}
		for _, device := range []string{"phone", "pump"} {
			if _, err := q.CreateDeviceReport(ctx, sitedb.CreateDeviceReportParams{ID: fmt.Sprint(device, i), CreatedByDeviceName: &device,
				DeviceBatteryPercent: new(float64(50 + i%50)), IsDeviceCharging: new(false), LoopStatusJson: &loop, LoopName: new("openaps"),
				OccurredAt: at, CreatedByIdentityName: "test"}); err != nil {
				b.Fatal(err)
			}
		}
	}
	v := settings.DefaultValues()
	on := &v.Alarms
	on.UrgentLow.Enabled, on.Low.Enabled, on.LowPrediction.Enabled, on.UrgentHigh.Enabled = true, true, true, true
	on.High.Enabled, on.FastRise.Enabled, on.FastDrop.Enabled, on.NoData.Enabled = true, true, true, true
	glucose := alarms.FromSettings(v)
	on.DeviceBatteryLow.Enabled, on.DeviceBatteryLow.Device = true, "phone"
	for _, bench := range []struct {
		name string
		on   []alarms.Alarm
	}{{"glucose alarms", glucose}, {"with the device battery alarm", alarms.FromSettings(v)}} {
		b.Run(bench.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				series := Last(ctx, q, 4*time.Hour, now, time.UTC)
				for _, alarm := range bench.on {
					if _, err := alarms.IsActive(alarm, series, now.UnixMilli()); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}
