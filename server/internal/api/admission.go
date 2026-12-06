package api

import (
	"context"
	"sync"
)

// ProviderAdmission allows independent arm requests to proceed together, but
// excludes them while a provider disable checks and commits.
type ProviderAdmission struct {
	mu             sync.Mutex
	readers        int
	writer         bool
	waitingWriters int
	change         chan struct{}
}

func (a *ProviderAdmission) Acquire(ctx context.Context, exclusive bool) (release func(), err error) {
	a.mu.Lock()
	if exclusive {
		a.waitingWriters++
	}
	for {
		if err := ctx.Err(); err != nil {
			if exclusive {
				a.waitingWriters--
				a.signalLocked()
			}
			a.mu.Unlock()
			return nil, err
		}
		if !a.writer && ((exclusive && a.readers == 0) || (!exclusive && a.waitingWriters == 0)) {
			if exclusive {
				a.waitingWriters--
				a.writer = true
			} else {
				a.readers++
			}
			a.mu.Unlock()
			return sync.OnceFunc(func() {
				a.mu.Lock()
				defer a.mu.Unlock()
				if exclusive {
					a.writer = false
				} else {
					a.readers--
				}
				a.signalLocked()
			}), nil
		}
		if a.change == nil {
			a.change = make(chan struct{})
		}
		change := a.change
		a.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-change:
		}
		a.mu.Lock()
	}
}

func (a *ProviderAdmission) signalLocked() {
	if a.change != nil {
		close(a.change)
		a.change = nil
	}
}
