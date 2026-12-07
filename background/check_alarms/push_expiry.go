package check_alarms

import (
	"time"

	"nighttroop.t1d.nz/utils/alarms"
)

// repeatMargin is how long a "started" or "repeated" push is still delivered for after its alarm's repeat is due: the
// repeat is found by the check of each minute and then sent, so with no margin a device that comes back in that time
// is told nothing until the repeat reaches it
const repeatMargin = 2 * time.Minute

// clearedExpiresIn is how long a "cleared" push is delivered for. It takes the place of the alarm the device shows, so
// it is tried for longer than the alarm was, but a device away for longer than this opens the app to fresh data and is
// not told of an alarm that ended hours ago.
const clearedExpiresIn = time.Hour

// pushExpiresIn is how long after it is sent the push service tries to deliver a notification's push to a device it
// cannot reach. That of an alarm that started or repeated ends just after its repeat is due, as the repeat, or
// "cleared", has the same collapse ID and takes its place: a device is never told of an alarm older than that, and
// while the alarm alerts there is always one push the service still tries.
func pushExpiresIn(n alarms.Notification) time.Duration {
	if n.Kind == alarms.Cleared {
		return clearedExpiresIn
	}
	return time.Duration(n.Type.RepeatMs())*time.Millisecond + repeatMargin
}
