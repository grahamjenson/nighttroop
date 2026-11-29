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

// Test pushes spend a site's push limit until half its burst is left, which stays for its other pushes, as Loop's
// remote commands. A refused test push spends nothing and says when one is let through again.
func TestSiteTestPushLeavesHalfThePushLimit(t *testing.T) {
	cfg := testutils.GetTestServerConfig()
	for _, test := range []struct{ burst, testPushes int }{{30, 15}, {7, 4}, {2, 1}, {1, 1}} {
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
			left := test.burst - test.testPushes
			for range 3 {
				allowed, wait := httputils.SiteTestPushWithinRateLimit(cfg, site)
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
