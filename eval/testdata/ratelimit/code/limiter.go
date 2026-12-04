package ratelimit

import (
	"sync"
	"time"
)

// Stats counts the limiter's decisions.
type Stats struct {
	Allowed  int64
	Rejected int64
}

// Limiter limits requests per key with one token bucket per key.
type Limiter struct {
	mu      sync.Mutex
	rate    float64
	burst   int
	idleTTL time.Duration
	buckets map[string]*bucket
	stats   Stats
	now     func() time.Time
}

// NewLimiter returns a limiter that refills ratePerSecond tokens per second
// up to burst, and forgets keys idle longer than idleTTL.
func NewLimiter(ratePerSecond float64, burst int, idleTTL time.Duration) *Limiter {
	return &Limiter{rate: ratePerSecond, burst: burst, idleTTL: idleTTL, buckets: map[string]*bucket{}, now: time.Now}
}

// Allow reports whether one request for key may proceed now. It never blocks.
func (l *Limiter) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{tokens: float64(l.burst), last: now}
		l.buckets[key] = b
	}
	if b.take(now, l.rate, l.burst) {
		l.stats.Allowed++
		return true
	}
	l.stats.Rejected++
	return false
}

// Cleanup removes buckets idle longer than the time-to-live and returns how
// many it removed.
func (l *Limiter) Cleanup() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := l.now().Add(-l.idleTTL)
	removed := 0
	for key, b := range l.buckets {
		if b.lastUsed.Before(cutoff) {
			delete(l.buckets, key)
			removed++
		}
	}
	return removed
}

// Stats returns the allowed and rejected counts so far.
func (l *Limiter) Stats() Stats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats
}
