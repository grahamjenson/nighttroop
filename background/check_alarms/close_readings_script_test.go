package check_alarms_test

import (
	"testing"

	"nighttroop.t1d.nz/tests/dsl/sugartest"
)

// A reading within a minute and 10 mg/dL of the one before it, which a summary keeps as the same glucose, starts
// its alarm at once: the alarm does not wait for the reading after
func TestAReadingCloseToTheOneBeforeItStartsItsAlarmAtOnce(t *testing.T) {
	const settings = `
		SET admin alarm_urgent_low_enabled true
		SET admin alarm_urgent_high_enabled true
		SET admin range_urgent_low_mgdl 70
		SET admin range_urgent_high_mgdl 250
	`
	tests := []struct{ name, script string }{
		{"72 then 68 in 30 seconds, urgent low 70", `
			GLUCOSE 100
			CHECK
			ASSERT_NOTHING_SENT
			WAIT 5m
			GLUCOSE 72
			CHECK
			ASSERT_NOTHING_SENT
			WAIT 30s
			GLUCOSE 68
			CHECK
			ASSERT_SENT admin urgent_low started
			ASSERT_ALERTING admin urgent_low
		`},
		{"248 then 252 in 30 seconds, urgent high 250", `
			GLUCOSE 200
			CHECK
			ASSERT_NOTHING_SENT
			WAIT 5m
			GLUCOSE 248
			CHECK
			ASSERT_NOTHING_SENT
			WAIT 30s
			GLUCOSE 252
			CHECK
			ASSERT_SENT admin urgent_high started
			ASSERT_ALERTING admin urgent_high
		`},
		{"a reading each minute that falls 2 mg/dL", `
			GLUCOSE 75
			CHECK
			ASSERT_NOTHING_SENT
			WAIT 1m
			GLUCOSE 73
			CHECK
			ASSERT_NOTHING_SENT
			WAIT 1m
			GLUCOSE 71
			CHECK
			ASSERT_NOTHING_SENT
			WAIT 1m
			GLUCOSE 69
			CHECK
			ASSERT_SENT admin urgent_low started
			ASSERT_ALERTING admin urgent_low
		`},
		{"a reading each minute that rises 2 mg/dL", `
			GLUCOSE 245
			CHECK
			ASSERT_NOTHING_SENT
			WAIT 1m
			GLUCOSE 247
			CHECK
			ASSERT_NOTHING_SENT
			WAIT 1m
			GLUCOSE 249
			CHECK
			ASSERT_NOTHING_SENT
			WAIT 1m
			GLUCOSE 251
			CHECK
			ASSERT_SENT admin urgent_high started
			ASSERT_ALERTING admin urgent_high
		`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			sugartest.Run(t, test.name, settings+test.script)
		})
	}
}
