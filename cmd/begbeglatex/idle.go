package main

import (
	"sync"
	"time"
)

// idleTimer fires once no browser is connected: beforeFirst after start if none ever connects,
// afterLast after the last SSE client leaves. A reload drops and reopens the stream within
// moments, so afterLast must stay well above that.
type idleTimer struct {
	mu        sync.Mutex
	timer     *time.Timer
	afterLast time.Duration
}

func newIdleTimer(beforeFirst, afterLast time.Duration, fire func()) *idleTimer {
	return &idleTimer{timer: time.AfterFunc(beforeFirst, fire), afterLast: afterLast}
}

// Clients is wired to the server's SSE client count.
func (t *idleTimer) Clients(n int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if n > 0 {
		t.timer.Stop()
	} else {
		t.timer.Reset(t.afterLast)
	}
}

func (t *idleTimer) Stop() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.timer.Stop()
}
