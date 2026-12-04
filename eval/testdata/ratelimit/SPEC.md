# Rate Limiter Spec

## Purpose

A Go library that limits how often each caller, identified by a string key, may act. It uses one token bucket per key.

## Requirements

- NewLimiter must create a limiter from a refill rate in tokens per second, a burst size, and an idle time-to-live.
- Allow must report whether one request for a key may proceed now, and take a token from that key's bucket when it may.
- No limiter method may block or sleep. Allow returns at once with true or false.
- Each key must have its own bucket. Keys never share tokens.
- Cleanup must remove buckets that have been idle longer than the time-to-live and return how many it removed.
- Stats must report how many requests were allowed and how many were rejected.
- The limiter must be safe for concurrent use by multiple goroutines.
- The limiter keeps all state in memory. It must not make network calls or use an external store.
