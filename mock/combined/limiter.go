package main

import (
	"sync"
	"time"
)

// ---------- one bucket ----------

type tokenBucket struct {
	mu         sync.Mutex
	tokens     float64   // tokens available right now
	capacity   float64   // max tokens the bucket can hold
	refillRate float64   // tokens added per second
	lastRefill time.Time // when tokens was last brought up to date
}

func newTokenBucket(ratePerSec int) *tokenBucket {
	return &tokenBucket{
		tokens:     float64(ratePerSec), // starts full
		capacity:   float64(ratePerSec),
		refillRate: float64(ratePerSec),
		lastRefill: time.Now(),
	}
}

// allow reports whether one request may go through, taking a token if so.
//
// TODO(you):
//   - add the tokens earned since lastRefill (never above capacity)
//   - if at least one token is available, take one and return true
//   - otherwise return false
//   - must be safe when many goroutines call allow on the same bucket
func (b *tokenBucket) allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()

	b.tokens += b.refillRate * now.Sub(b.lastRefill).Seconds()
	if b.tokens > b.capacity {
		b.tokens = b.capacity
	}
	b.lastRefill = now

	if b.tokens >= 1 {
		b.tokens -= 1
		return true
	}
	return false
}

// ---------- one bucket per merchant ----------

type limiter struct {
	mu      sync.Mutex
	buckets map[string]*tokenBucket
	rate    int
}

func newLimiter(ratePerSec int) *limiter {
	return &limiter{
		buckets: make(map[string]*tokenBucket),
		rate:    ratePerSec,
	}
}

// allow finds (or creates) the merchant's bucket and asks it.
//
// TODO(you):
//   - two concurrent first requests for the same merchant must end up
//     sharing ONE bucket, not two
//   - one merchant must never wait on another merchant's bucket
func (l *limiter) allow(merchantID string) bool {
	l.mu.Lock()

	bucket, exists := l.buckets[merchantID]

	if !exists {
		bucket = newTokenBucket(l.rate)
		l.buckets[merchantID] = bucket
	}
	l.mu.Unlock()
	return bucket.allow()

}
