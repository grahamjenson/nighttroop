package alarms

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The urgent alarms, the low and the predicted low are critical, and the others are not
func TestCritical(t *testing.T) {
	var critical []Type
	for _, alarm := range Types {
		if alarm.Critical() {
			critical = append(critical, alarm)
		}
	}
	require.Equal(t, []Type{UrgentLow, Low, PredictedLow, UrgentHigh}, critical)
}
