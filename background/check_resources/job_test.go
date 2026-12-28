package check_resources

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/utils/testutils"
)

// A check finds the DBs' disk nearly full when less than DiskRefuseFreeMB is free, so sites are not created and their
// writes are refused, and finds it has room again once more is free
func TestCheckRefusesWhileDiskNearlyFull(t *testing.T) {
	cfg, controlDB := testutils.NewControlDB(t)
	refuse := cfg.DiskRefuseFreeMB
	t.Cleanup(func() { cfg.DiskRefuseFreeMB = refuse })

	// No disk has this many MB free
	cfg.DiskRefuseFreeMB = 1 << 40
	require.NoError(t, Check(t.Context(), cfg, controlDB, time.Now()))
	require.True(t, controlDB.DiskFull())

	cfg.DiskRefuseFreeMB = 0
	require.NoError(t, Check(t.Context(), cfg, controlDB, time.Now().Add(time.Second)))
	require.False(t, controlDB.DiskFull())
}

// The resources are checked at the second sample of the CPU, 10 seconds after start, then at each sixth, 30 seconds
func TestTheResourcesAreCheckedAtEachSixthSample(t *testing.T) {
	checks := []int{}
	for sample := 1; sample <= 20; sample++ {
		if isCheck(sample) {
			checks = append(checks, sample)
		}
	}
	require.Equal(t, []int{2, 8, 14, 20}, checks)
}
