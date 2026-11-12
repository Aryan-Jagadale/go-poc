package main

import (
	"context"
	"errors"
	"sync"
	"time"
)

var (
	// ErrTransient wraps a retryable failure. Only errors that wrap this
	// sentinel are retried; everything else is permanent.
	ErrTransient = errors.New("transient error")

	// ErrDeclined is a permanent charge failure (card declined, bad account, etc).
	ErrDeclined = errors.New("charge declined")
)

// ChargeFunc sends a charge to the bank. It returns nil on success,
// an error wrapping ErrTransient for retryable failures, or any other
// error (e.g. ErrDeclined) for permanent failures.
type ChargeFunc func(ctx context.Context, p Payment) error

const baseRetryDelay = 100 * time.Millisecond

// chargeWithRetry calls charge up to maxAttempts times.
//
// TODO(you):
//   - call charge(ctx, p)
//   - if nil -> return nil (success)
//   - if the error wraps ErrTransient AND attempts remain:
//     wait baseRetryDelay * 2^attempt before the next attempt,
//     but stop waiting and return ctx.Err() if ctx is cancelled
//     (hint: select on time.After vs ctx.Done — Drill 8 pattern)
//   - if the error does NOT wrap ErrTransient -> return it immediately
//     (permanent failure, no retry)
//   - after maxAttempts, return the last error
//
// The backoff doubles each try: 100ms, 200ms, 400ms, ...
func chargeWithRetry(ctx context.Context, p Payment, charge ChargeFunc, maxAttempts int) error {
	attempt := 0
	for {
		err := charge(ctx, p)
		if err == nil {
			return nil
		}

		if !errors.Is(err, ErrTransient) {
			return err
		}

		attempt++
		if attempt >= maxAttempts {
			return err
		}

		delay := baseRetryDelay * (1 << (attempt - 1)) // exponential backoff
		select {
		case <-time.After(delay):
			continue
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// ---------- dead-letter queue ----------

// DLQ stores payments that failed after all retries.
type DLQ struct {
	mu    sync.Mutex
	items []Payment
}

func (d *DLQ) Push(p Payment) {
	d.mu.Lock()
	d.items = append(d.items, p)
	d.mu.Unlock()
}

func (d *DLQ) Items() []Payment {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]Payment, len(d.items))
	copy(out, d.items)
	return out
}
