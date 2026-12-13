package check_alarms_test

import (
	"testing"

	"nighttroop.t1d.nz/tests/dsl/sugartest"
)

func TestNoDataStartsOnThePeriodicCheck(t *testing.T) {
	sugartest.Run(t, t.Name(), `
		SET admin alarm_no_data_enabled true
		SET admin alarm_no_data_minutes 20
		GLUCOSE 100
		CHECK
		ASSERT_NOTHING_SENT

		WAIT 20m
		# No reading changed, so the check of changed sites does not check the site
		CHECK
		ASSERT_NOTHING_SENT
		CHECK ALL
		ASSERT_SENT admin no_data started
		ASSERT_ALERTING admin no_data
		ASSERT_NOT_SENT pwd_phone
		ASSERT_NOT_SENT read_only
	`)
}

func TestALowWaitsFromTheLastReadingAtOrOverIt(t *testing.T) {
	sugartest.Run(t, t.Name(), `
		SET site alarm_low_enabled true
		SET site alarm_low_minutes 5
		SET site range_low_mgdl 72
		GLUCOSE 100
		WAIT 3m
		GLUCOSE 70
		CHECK
		# A reading at or over it was 3 minutes ago
		ASSERT_NOTHING_SENT

		# It is 5 minutes since a reading at or over it, for each of the site's identities
		WAIT 2m
		GLUCOSE 70
		CHECK
		ASSERT_SENT admin low started
		ASSERT_SENT pwd_phone low started
		ASSERT_SENT read_only low started
	`)
}

// No data stays on over a gap longer than the longest alarm, as the check reads the newest reading however old it is
func TestNoDataLastsOverALongGap(t *testing.T) {
	sugartest.Run(t, t.Name(), `
		SET admin alarm_no_data_enabled true
		SET admin alarm_no_data_minutes 20
		GLUCOSE 100
		CHECK
		WAIT 20m
		CHECK ALL
		ASSERT_SENT admin no_data started

		WAIT 3h
		CHECK ALL
		ASSERT_SENT admin no_data repeated
		ASSERT_ALERTING admin no_data
	`)
}

// No data is measured from the newest CGM reading, so a meter reading long after it neither counts as data nor moves
// the readings read back past the CGM's
func TestNoDataIsMeasuredFromTheNewestCGMReading(t *testing.T) {
	sugartest.Run(t, t.Name(), `
		SET admin alarm_no_data_enabled true
		SET admin alarm_no_data_minutes 20
		GLUCOSE 100
		WAIT 3h
		METER 110
		# A reading that arrives, a meter's too, holds the alarms of a site whose newest CGM reading is old, for 30
		# seconds, as it can be the first of a backlog
		WAIT 30s
		CHECK ALL
		ASSERT_SENT admin no_data started
	`)
}

// A listed device's status under the battery percent starts the alarm on the check of changed sites, its charging
// clears it, and its going quiet for the minutes starts it again on the periodic check
func TestDeviceBatteryAlarm(t *testing.T) {
	sugartest.Run(t, t.Name(), `
		SET admin alarm_device_battery_low_enabled true
		SET admin alarm_device_battery_low_device phone
		# Only the device chosen is checked
		BATTERY other 5
		CHECK
		ASSERT_NOTHING_SENT
		BATTERY phone 50
		CHECK
		ASSERT_NOTHING_SENT

		WAIT 5m
		BATTERY phone 15
		CHECK
		ASSERT_SENT admin device_battery started

		WAIT 1m
		BATTERY phone 15 CHARGING
		CHECK
		ASSERT_SENT admin device_battery cleared

		WAIT 30m
		CHECK ALL
		ASSERT_SENT admin device_battery started
	`)
}
