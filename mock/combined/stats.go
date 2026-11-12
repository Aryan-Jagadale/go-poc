package main

import "sync"

// PaymentOutcome is what a worker sends to the pipeline after processing.
type PaymentOutcome struct {
	MerchantID string
	Success    bool
}

// MerchantStats holds per-merchant totals.
type MerchantStats struct {
	Successes int64 `json:"successes"`
	Failures  int64 `json:"failures"`
}

// statsCollector is the pipeline stage: it reads outcomes from workers
// and keeps running totals. One goroutine runs it.
type statsCollector struct {
	mu      sync.RWMutex
	stats   map[string]*MerchantStats
	results chan PaymentOutcome // workers send here
	done    chan struct{}       // closed when run() exits
}

func newStatsCollector(bufSize int) *statsCollector {
	return &statsCollector{
		stats:   make(map[string]*MerchantStats),
		results: make(chan PaymentOutcome, bufSize),
		done:    make(chan struct{}),
	}
}

// snapshot returns a copy of the stats for GET /stats.
func (sc *statsCollector) snapshot() map[string]*MerchantStats {
	sc.mu.RLock()
	defer sc.mu.RUnlock()
	out := make(map[string]*MerchantStats, len(sc.stats))
	for k, v := range sc.stats {
		cp := *v
		out[k] = &cp
	}
	return out
}

// run is the pipeline goroutine. It reads from sc.results until the
// channel is closed, updating per-merchant counts.
//
// TODO(you):
//   - close sc.done when run returns (so Close knows the pipeline finished)
//   - range over sc.results
//   - for each outcome, find or create the MerchantStats entry and
//     increment Successes or Failures
//   - the snapshot() method reads stats under RLock, so your writes
//     need the write side of the same lock
func (sc *statsCollector) run() {
	defer close(sc.done)

	for o := range sc.results {
		sc.mu.Lock()
		ms, ok := sc.stats[o.MerchantID]
		if !ok {
			ms = &MerchantStats{}
			sc.stats[o.MerchantID] = ms
		}
		if o.Success {
			ms.Successes++
		} else {
			ms.Failures++
		}
		sc.mu.Unlock()
	}

}
