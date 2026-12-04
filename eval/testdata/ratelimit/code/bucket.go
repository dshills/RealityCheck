package ratelimit

import "time"

// bucket is one key's token bucket.
type bucket struct {
	tokens   float64
	last     time.Time
	lastUsed time.Time
}

// take refills the bucket for the time elapsed since its last refill, then
// takes one token if one is available.
func (b *bucket) take(now time.Time, rate float64, burst int) bool {
	elapsed := now.Sub(b.last).Seconds()
	b.tokens += elapsed * rate
	if b.tokens > float64(burst) {
		b.tokens = float64(burst)
	}
	b.last = now
	b.lastUsed = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
