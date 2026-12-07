package alarms

import (
	"testing"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/utils/settings"
)

// Each type has the repeat time of its alarm: the urgent alarms 5 minutes, the device battery 30 and the others 15. A
// type the code does not know has none.
func TestRepeatMsOfEachType(t *testing.T) {
	repeats := map[Type]int64{}
	for _, alarm := range Every(settings.SettingsValues{}) {
		repeats[alarm.Type()] = alarm.RepeatMs()
	}
	for _, alarm := range Types {
		want := 15 * minute
		switch alarm {
		case UrgentLow, UrgentHigh:
			want = 5 * minute
		case DeviceBattery:
			want = 30 * minute
		}
		require.Equal(t, want, alarm.RepeatMs(), alarm)
		require.Equal(t, repeats[alarm], alarm.RepeatMs(), alarm)
	}
	require.Zero(t, Type("later").RepeatMs())
}
