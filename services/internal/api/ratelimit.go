package api

import (
	"sync"
	"time"
)

// limiter is a per-key sliding-window counter: at most n events per window.
// In-process only; with several API replicas each enforces its own share.
type limiter struct {
	n      int
	window time.Duration

	mu     sync.Mutex
	events map[string][]time.Time
}

func newLimiter(n int, window time.Duration) *limiter {
	return &limiter{n: n, window: window, events: map[string][]time.Time{}}
}

// allow records an event for key and reports whether it is within the limit.
// n <= 0 disables the limit.
func (l *limiter) allow(key string, now time.Time) bool {
	if l == nil || l.n <= 0 {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	cut := now.Add(-l.window)
	ev := l.events[key]
	i := 0
	for i < len(ev) && ev[i].Before(cut) {
		i++
	}
	ev = ev[i:]
	if len(ev) >= l.n {
		l.events[key] = ev
		return false
	}
	l.events[key] = append(ev, now)
	if len(l.events) > 10000 { // drop stale keys
		for k, v := range l.events {
			if len(v) == 0 || v[len(v)-1].Before(cut) {
				delete(l.events, k)
			}
		}
	}
	return true
}
