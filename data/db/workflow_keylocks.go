package db

import (
	"sync"
)

// The locks the runner of the workflows holds (workflow_runner.go): one for each key, as a workflow's ID

// keyLocks are a lock for each key, kept only while it is held or waited for
type keyLocks struct {
	mu    sync.Mutex
	locks map[string]*keyLock
}

type keyLock struct {
	sync.Mutex
	users int
}

// lock waits for a key's lock, and is the unlock
func (l *keyLocks) lock(key string) (unlock func()) {
	unlock, _ = l.take(key, true)
	return unlock
}

// tryLock takes a key's lock if nothing holds or waits for it, and is the unlock, or false
func (l *keyLocks) tryLock(key string) (unlock func(), ok bool) { return l.take(key, false) }

func (l *keyLocks) take(key string, wait bool) (unlock func(), ok bool) {
	l.mu.Lock()
	if l.locks == nil {
		l.locks = map[string]*keyLock{}
	}
	k := l.locks[key]
	if k != nil && !wait {
		l.mu.Unlock() // a lock that is kept is held or waited for
		return nil, false
	} else if k == nil {
		k = &keyLock{}
		l.locks[key] = k
	}
	k.users++
	l.mu.Unlock()
	k.Lock()
	return func() {
		k.Unlock()
		l.mu.Lock()
		defer l.mu.Unlock()
		if k.users--; k.users == 0 {
			delete(l.locks, key)
		}
	}, true
}
