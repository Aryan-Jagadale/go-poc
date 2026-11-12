package main

import "sync"

// Result is what processPayment produces, stored forever by the idempotency map.
type Result struct {
	Status string // "success", "declined", "failed", "error"
	Err    error
}

type idempotencyEntry struct {
	done   chan struct{} // closed when result is set
	result Result
}

type idempotencyMap struct {
	mu      sync.Mutex
	entries map[string]*idempotencyEntry
}

func newIdempotencyMap() *idempotencyMap {
	return &idempotencyMap{entries: make(map[string]*idempotencyEntry)}
}

// Do ensures fn runs EXACTLY ONCE for each key.
//
// This is almost identical to flightGroup.Do, with ONE key difference:
// flightGroup deletes the key after fn returns, so the next Do runs fn again.
// Here, the entry stays forever, so a duplicate always returns the stored result.
//
// Three cases:
//  1. Key not seen before     -> you are the leader: run fn, store result, close done
//  2. Key in progress         -> wait on done, return stored result (never run fn)
//  3. Key already completed   -> done is already closed, <-done returns at once
//
// Cases 2 and 3 are handled by the same code path.
//
// TODO(you)
func (m *idempotencyMap) Do(key string, fn func() Result) Result {
	m.mu.Lock()
	entry, exists := m.entries[key]
	if !exists {
		entry = &idempotencyEntry{
			done: make(chan struct{}),
		}
		m.entries[key] = entry
	}
	m.mu.Unlock()

	if !exists {
		entry.result = fn()
		close(entry.done)
	} else {
		<-entry.done
	}

	return entry.result
}
