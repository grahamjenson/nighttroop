package sugartest_test

import (
	"testing"

	"nighttroop.t1d.nz/tests/dsl/sugartest"
)

func TestAReadingBelowUrgentLowStartsItsAlarm(t *testing.T) {
	sugartest.Run(t, "urgent low", `
		SET admin alarm_urgent_low_enabled true
		SET admin range_urgent_low_mgdl 70
		GLUCOSE 100
		CHECK
		ASSERT_NOTHING_SENT
		ASSERT_ALERTING admin
		WAIT 5m
		GLUCOSE 60
		CHECK
		ASSERT_SENT admin urgent_low started
		ASSERT_ALERTING admin urgent_low
		ASSERT glucose < 70
		ASSERT_NOT glucose > 70
		WAIT 5m
		GLUCOSE 90
		CHECK
		ASSERT_SENT admin urgent_low cleared
		ASSERT_ALERTING admin
	`)
}

func TestLoopGivesTheIOBAndCOB(t *testing.T) {
	sugartest.Run(t, "loop", `
		GLUCOSE 120
		LOOP IOB 1.5 COB 20
		ASSERT iob = 1.5
		ASSERT cob = 20
		WAIT 5m
		LOOP IOB 1.2
		ASSERT iob = 1.2
	`)
}

func TestTreatmentsGoIn(t *testing.T) {
	sugartest.Run(t, "treatments", `
		GLUCOSE 120
		CARBS 30
		BOLUS 2.5
		ASSERT carbs = 30 in last 5m
		ASSERT insulin = 2.5 in last 5m
		TEMP_BASAL 0.5 30m
		TREATMENT {"eventType": "Note", "notes": "a walk"}
	`)
}

func TestABatteryAndAMeterReadingGoIn(t *testing.T) {
	sugartest.Run(t, "battery and meter", `
		BATTERY phone 15
		ASSERT last(battery{device="phone"}) = 15
		ASSERT_NOT last(charging{device="phone"}) = 1
		WAIT 1m
		BATTERY phone 16 CHARGING
		ASSERT last(charging{device="phone"}) = 1
		GLUCOSE 100
		WAIT 5m
		METER 150
		# A meter reading is not a CGM's, so it is not the glucose
		ASSERT glucose = 100
	`)
}
