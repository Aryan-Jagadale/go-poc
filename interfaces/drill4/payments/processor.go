// Package payments charges customers through a bank.
package payments

import (
	"context"
	"drill4/bank"
	"errors"
	"fmt"
	"sync"
	"time"
)

type Payment struct {
	ID        string // unique per payment; reused on retries
	AccountID string
	Amount    int64 // paise
}

type Result struct {
	TxnID    string
	Attempts int // how many times the bank was called for this result
}

type Config struct {
	PerTryTimeout time.Duration // deadline for ONE bank call
	MaxAttempts   int           // total bank calls allowed, including the first
}

// TODO (design): Processor is welded to the concrete *bank.Client, so it
// cannot be tested without a real bank. Introduce an interface so that
// tests can pass a fake.
//   - Which methods does Processor actually call?
//   - Which package should the interface live in, and why?
//   - Add a compile-time check that the real *bank.Client still fits.

// pending is a payment that one goroutine is charging right now.
// Others with the same ID wait on done, then read result/err.
type pending struct {
	done   chan struct{}
	result Result
	err    error
}

type Processor struct {
	client            PaymentGateway
	cfg               Config
	mu                sync.Mutex
	idempotentResults map[string]Result   // ID -> succeeded result
	inFlight          map[string]*pending // ID -> being charged right now
}

// NewProcessor wires a processor to a bank.
func NewProcessor(client PaymentGateway, cfg Config) *Processor {
	return &Processor{
		client:            client,
		cfg:               cfg,
		idempotentResults: make(map[string]Result),
		inFlight:          make(map[string]*pending),
	}
}

// Pay charges p.Amount to p.AccountID.
//
// Requirements:
//  1. Each bank call gets its own deadline of cfg.PerTryTimeout.
//  2. Retry transient failures (bank.ErrUnavailable, or a call that hit its
//     per-try deadline) up to cfg.MaxAttempts total calls.
//  3. Never retry bank.ErrDeclined.
//  4. Stop immediately if the caller's ctx is done; do not keep retrying.
//  5. Every attempt sends IdempotencyKey = p.ID.
//  6. Errors must stay inspectable: errors.Is(err, bank.ErrDeclined) etc.
//  7. Idempotent: once p.ID has succeeded, paying it again returns the same
//     Result without calling the bank.
//  8. Safe for concurrent use. If many goroutines Pay the SAME p.ID at the
//     same time, the bank is charged at most once and all get the same Result.
func (p *Processor) Pay(ctx context.Context, pay Payment) (Result, error) {
	p.mu.Lock()

	// 1. Already paid? Return the saved result, no bank call.
	if result, ok := p.idempotentResults[pay.ID]; ok {
		p.mu.Unlock()
		return result, nil
	}

	// 2. Someone else is charging this ID right now? Wait for their outcome.
	if pd, ok := p.inFlight[pay.ID]; ok {
		p.mu.Unlock()
		select {
		case <-pd.done:
			return pd.result, pd.err
		case <-ctx.Done():
			return Result{}, ctx.Err()
		}
	}

	// 3. Nobody is: mark it pending BEFORE unlocking, so latecomers wait.
	pd := &pending{done: make(chan struct{})}
	p.inFlight[pay.ID] = pd
	p.mu.Unlock()

	pd.result, pd.err = p.charge(ctx, pay)

	// 4. Publish the outcome, then wake every waiter.
	p.mu.Lock()
	delete(p.inFlight, pay.ID)
	if pd.err == nil {
		p.idempotentResults[pay.ID] = pd.result
	}
	p.mu.Unlock()
	close(pd.done)

	return pd.result, pd.err
}

// charge calls the bank with per-try timeouts and retries.
func (p *Processor) charge(ctx context.Context, pay Payment) (Result, error) {
	chargeReq := bank.ChargeRequest{
		IdempotencyKey: pay.ID,
		AccountID:      pay.AccountID,
		Amount:         pay.Amount,
	}
	var lastErr error

	for attempt := 1; attempt <= p.cfg.MaxAttempts; attempt++ {
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}

		attemptCtx, cancel := context.WithTimeout(ctx, p.cfg.PerTryTimeout)

		receipt, err := p.client.Charge(attemptCtx, chargeReq)
		cancel()
		if err == nil {
			return Result{TxnID: receipt.TxnID, Attempts: attempt}, nil
		}
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		lastErr = fmt.Errorf("payment %s attempt %d: %w", pay.ID, attempt, err)

		if errors.Is(err, bank.ErrUnavailable) || errors.Is(err, context.DeadlineExceeded) {
			continue
		} else {
			break
		}
	}
	return Result{}, lastErr

}

type PaymentGateway interface {
	Charge(ctx context.Context, req bank.ChargeRequest) (bank.Receipt, error)
}

var _ PaymentGateway = (*bank.Client)(nil) // compile-time check that *bank.Client implements PaymentGateway
