package check_alarms

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// drained is each site ready, the first marked first, as next(false) gives them, each then done
func drained(q *queue) []string {
	var sites []string
	for {
		site, ok := q.next(false)
		if !ok {
			return sites
		}
		sites = append(sites, site)
		q.done(site)
	}
}

// Many marks of a site make one check, and a site marked while it is checked is checked again once it is done
func TestQueueMarks(t *testing.T) {
	q := newQueue()
	q.mark("a")
	q.mark("b")
	q.mark("a")
	require.Equal(t, []string{"a", "b"}, drained(q))
	require.Empty(t, drained(q))

	q.mark("a")
	site, ok := q.next(false)
	require.True(t, ok)
	require.Equal(t, "a", site)
	q.mark("a")
	q.mark("a")
	_, ok = q.next(false)
	require.False(t, ok, "a site is checked by one worker at a time")
	q.done("a")
	require.Equal(t, []string{"a"}, drained(q))
}

// A site's timer marks it at its time, a new time takes the place of the last, and a zero time sets none
func TestQueueTimers(t *testing.T) {
	q := newQueue()
	now := time.Now()
	q.at("a", now.Add(time.Hour), now)
	q.at("a", now.Add(10*time.Millisecond), now)
	q.at("b", now.Add(10*time.Millisecond), now)
	q.at("b", time.Time{}, now)
	var marked []string
	require.Eventually(t, func() bool {
		marked = append(marked, drained(q)...)
		return len(marked) > 0
	}, time.Second, time.Millisecond)
	require.Never(t, func() bool { return len(drained(q)) > 0 }, 50*time.Millisecond, 5*time.Millisecond)
	require.Equal(t, []string{"a"}, marked, "a is marked once, at its new time, and b never")
}

// Stopping the queue stops its timers and ends the workers waiting
func TestQueueStop(t *testing.T) {
	q := newQueue()
	now := time.Now()
	q.at("a", now.Add(20*time.Millisecond), now)
	ended := make(chan bool)
	go func() {
		_, ok := q.next(true)
		ended <- ok
	}()
	q.stop()
	require.False(t, <-ended)
	q.at("b", now, now)
	require.Never(t, func() bool { return len(drained(q)) > 0 }, 50*time.Millisecond, 5*time.Millisecond)
}
