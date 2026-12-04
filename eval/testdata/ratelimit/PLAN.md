# Rate Limiter Plan

## Phase 1 — Buckets

1. Implement a token bucket with a take method that refills by elapsed time and caps at the burst size.

## Phase 2 — Limiter

1. Implement Limiter with NewLimiter and Allow, keeping a bucket per key in a mutex-guarded map.
2. Add Cleanup, which removes buckets idle longer than the time-to-live.
3. Add Stats with allowed and rejected counters.
