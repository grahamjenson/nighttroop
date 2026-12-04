package check_alarms

import (
	"slices"
	"sync"
	"time"
)

// queue is the sites due a check: a site is marked by an event or its timer, and a worker checks it. A site is
// checked by one worker at a time, and a site marked while it is checked is checked again after, so many marks make
// one check. Marking never blocks, so an event's handler never makes its publisher wait.
type queue struct {
	lock sync.Mutex
	// changed is signalled as a site becomes ready, or one stops running
	changed *sync.Cond
	// due are the sites marked since their last check started, and when each was first marked
	due map[string]time.Time
	// ready are the due sites not being checked, the first marked first
	ready []string
	// running are the sites being checked
	running map[string]bool
	// timers mark each site at its next deadline
	timers  map[string]*time.Timer
	stopped bool
}

func newQueue() *queue {
	q := &queue{due: map[string]time.Time{}, running: map[string]bool{}, timers: map[string]*time.Timer{}}
	q.changed = sync.NewCond(&q.lock)
	return q
}

// mark makes a site due a check
func (q *queue) mark(siteID string) {
	q.lock.Lock()
	defer q.lock.Unlock()
	if _, due := q.due[siteID]; due {
		return
	}
	q.due[siteID] = time.Now()
	if !q.running[siteID] {
		q.ready = append(q.ready, siteID)
		q.changed.Signal()
	}
}

// next is a ready site, which is then running until done. With wait it waits for one, unless the queue is stopped;
// without, it is false when none is ready.
func (q *queue) next(wait bool) (string, bool) {
	q.lock.Lock()
	defer q.lock.Unlock()
	for len(q.ready) == 0 {
		if !wait || q.stopped {
			return "", false
		}
		q.changed.Wait()
	}
	siteID := q.ready[0]
	q.ready = q.ready[1:]
	delete(q.due, siteID)
	q.running[siteID] = true
	return siteID, true
}

// done ends a site's check, and readies it again if it was marked during it
func (q *queue) done(siteID string) {
	q.lock.Lock()
	defer q.lock.Unlock()
	delete(q.running, siteID)
	if _, due := q.due[siteID]; due {
		q.ready = append(q.ready, siteID)
		q.changed.Signal()
	}
}

// waiting are the sites first marked before before and not yet checked, as their check is late
func (q *queue) waiting(before time.Time) []string {
	q.lock.Lock()
	defer q.lock.Unlock()
	var late []string
	for siteID, marked := range q.due {
		if marked.Before(before) {
			late = append(late, siteID)
		}
	}
	slices.Sort(late)
	return late
}

// at marks a site at a time, in place of its last timer, or at no time when it is zero
func (q *queue) at(siteID string, when time.Time, now time.Time) {
	q.lock.Lock()
	defer q.lock.Unlock()
	if timer := q.timers[siteID]; timer != nil {
		timer.Stop()
		delete(q.timers, siteID)
	}
	if !when.IsZero() && !q.stopped {
		q.timers[siteID] = time.AfterFunc(max(when.Sub(now), 0), func() { q.mark(siteID) })
	}
}

// stop stops the timers, and wakes the workers waiting, which then end
func (q *queue) stop() {
	q.lock.Lock()
	defer q.lock.Unlock()
	q.stopped = true
	for siteID, timer := range q.timers {
		timer.Stop()
		delete(q.timers, siteID)
	}
	q.changed.Broadcast()
}
