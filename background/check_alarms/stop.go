package check_alarms

import (
	"context"
	"log/slog"
	"time"

	"nighttroop.t1d.nz/data/db"
)

// StopTimeout is the longest Stop waits for the pushes being sent: all a check's pushes have, and time to record them
const StopTimeout = pushTimeout + 5*time.Second

// Stop has every later check do nothing, and every later push not start, and waits for the pushes being sent, at most
// timeout, as a push service that hangs must not hang the server's stop. A push that does not start is sent again by
// the workflow runner of the next server, as its effect is not sent. A push it does not wait for records nothing of
// what it sent. It is whether all were sent.
func (c *Checker) Stop(timeout time.Duration) bool {
	c.stopLock.Lock()
	c.stopped = true
	c.stopLock.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.pushing.Wait()
	}()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		slog.Error("Stopping the alarm checker: alarm pushes are still being sent, and what they sent is not recorded", "timeout", timeout)
		return false
	}
}

// send starts a site's pushes, unless the checker stopped: Stop waits for the pushes that started before it, and one
// that starts after it began would not be waited for. It is whether they started.
func (c *Checker) send(ctx context.Context, siteID string, pushes []db.AlarmPush) bool {
	c.stopLock.Lock()
	defer c.stopLock.Unlock()
	if c.stopped {
		return false
	}
	c.push(ctx, siteID, pushes)
	return true
}
