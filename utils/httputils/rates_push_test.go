package httputils_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/testutils"
)

// Test pushes spend a site's push limit until three quarters of its burst are left, and alarm pushes until half is
// left, which stays for its other pushes, as Loop's remote commands. A refused push spends nothing and says when one
// is let through again.
func TestSitePushesLeavePartsOfThePushLimit(t *testing.T) {
	cfg := testutils.GetTestServerConfig()
	for _, test := range []struct{ burst, testPushes, alarmPushes int }{{30, 8, 7}, {7, 2, 2}, {2, 1, 0}, {1, 1, 0}} {
		t.Run(fmt.Sprintf("burst %d", test.burst), func(t *testing.T) {
			site := fmt.Sprintf("testpush%d", test.burst)
			limiter := cfg.RateLimiters.SitePushLimiter(site)
			limiter.SetLimit(rate.Every(time.Minute))
			limiter.SetBurst(test.burst)

			for i := range test.testPushes {
				allowed, wait := httputils.SiteTestPushWithinRateLimit(cfg, site)
				require.True(t, allowed, "test push %d", i)
				require.Zero(t, wait)
			}
			for range 3 {
				allowed, wait := httputils.SiteTestPushWithinRateLimit(cfg, site)
				require.False(t, allowed)
				require.InDelta(t, 60, wait, 1)
			}
			require.InDelta(t, test.burst-test.testPushes, limiter.Tokens(), 0.1)

			// The next are for the site's alarm pushes, which the test pushes did not spend
			for i := range test.alarmPushes {
				allowed, wait := httputils.SiteAlarmPushWithinRateLimit(cfg, site)
				require.True(t, allowed, "alarm push %d", i)
				require.Zero(t, wait)
			}
			left := test.burst - test.testPushes - test.alarmPushes
			for range 3 {
				allowed, wait := httputils.SiteAlarmPushWithinRateLimit(cfg, site)
				require.False(t, allowed)
				require.InDelta(t, 60, wait, 1)
			}
			require.InDelta(t, left, limiter.Tokens(), 0.1)

			// The rest are for the site's other pushes
			for i := range left {
				allowed, _ := httputils.WithinRateLimitAll(limiter)
				require.True(t, allowed, "push %d", i)
			}
			allowed, _ := httputils.WithinRateLimitAll(limiter)
			require.False(t, allowed)

			// A limit that does not refill has no time to wait for
			limiter.SetLimit(0)
			allowed, wait := httputils.SiteTestPushWithinRateLimit(cfg, site)
			require.False(t, allowed)
			require.Zero(t, wait)
		})
	}
}
