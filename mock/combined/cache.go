package main

import (
	"context"
	"sync"
	"time"
)

type MerchantConfig struct {
	MerchantID string
	Enabled    bool
	MaxAmount  int64
}

// ConfigLoader fetches one merchant's config (slow: think DB or another service).
type ConfigLoader func(ctx context.Context, merchantID string) (MerchantConfig, error)

// ---------- singleflight ----------

// call is one in-flight load that other goroutines can wait on.
type call struct {
	done chan struct{} // closed when val and err are set
	val  MerchantConfig
	err  error
}

type flightGroup struct {
	mu    sync.Mutex
	calls map[string]*call // key -> load currently in flight
}

// Do runs fn once per key at a time. Callers that arrive while fn is
// running for the same key wait and get the SAME result. Once fn returns,
// the next Do for that key runs fn again (Do itself caches nothing).
//
// TODO(you)
func (g *flightGroup) Do(key string, fn func() (MerchantConfig, error)) (MerchantConfig, error) {
	g.mu.Lock()
	if c := g.calls[key]; c != nil {
		g.mu.Unlock()
		<-c.done
		return c.val, c.err
	}
	c := &call{done: make(chan struct{})}
	g.calls[key] = c
	g.mu.Unlock()

	val, err := fn()
	c.val = val
	c.err = err
	close(c.done)

	g.mu.Lock()
	delete(g.calls, key)
	g.mu.Unlock()

	return val, err
}

// ---------- TTL cache in front of the loader ----------

type cacheEntry struct {
	cfg       MerchantConfig
	expiresAt time.Time
}

type configCache struct {
	mu      sync.Mutex
	entries map[string]cacheEntry
	ttl     time.Duration
	load    ConfigLoader
	group   flightGroup
}

func newConfigCache(load ConfigLoader, ttl time.Duration) *configCache {
	return &configCache{
		entries: make(map[string]cacheEntry),
		ttl:     ttl,
		load:    load,
		group:   flightGroup{calls: make(map[string]*call)},
	}
}

// Get returns the merchant's config: from the cache if it is fresh,
// otherwise through ONE shared load.
//
// TODO(you):
//   - fresh entry (not expired) -> return it, no load
//   - otherwise load through c.group so 100 concurrent misses = 1 load
//   - store successful loads with expiresAt = now + ttl
//   - never cache an error
func (c *configCache) Get(ctx context.Context, merchantID string) (MerchantConfig, error) {
	c.mu.Lock()
	if entry, ok := c.entries[merchantID]; ok && time.Now().Before(entry.expiresAt) {
		c.mu.Unlock()
		return entry.cfg, nil
	}
	c.mu.Unlock()

	cfg, err := c.group.Do(merchantID, func() (MerchantConfig, error) {
		cfgg, errr := c.load(ctx, merchantID)

		if errr == nil {
			c.mu.Lock()
			c.entries[merchantID] = cacheEntry{
				cfg:       cfgg,
				expiresAt: time.Now().Add(c.ttl),
			}
			c.mu.Unlock()
		}
		return cfgg, errr
	})

	return cfg, err
}
