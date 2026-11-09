package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

var errNotImplemented = errors.New("not implemented")

var (
	// ErrTransient means the gateway had a temporary problem. Trying again
	// may work.
	ErrTransient = errors.New("gateway: temporary failure")
	// ErrDeclined means the bank said no. Trying again will not change that.
	ErrDeclined = errors.New("gateway: card declined")
	// ErrClosed is returned by Pay once Shutdown has been called.
	ErrClosed = errors.New("processor: shutting down")
)

// Request is one payment. IdemKey is chosen by the client and is the same
// every time the client retries this payment, so it identifies "this payment"
// across retries, double clicks and network timeouts.
type Request struct {
	IdemKey string
	Account string
	Amount  int64 // paise
}

// Gateway charges a payment at the bank and returns its transaction ID. It
// returns early with ctx.Err() if ctx is cancelled.
type Gateway func(ctx context.Context, req Request) (txnID string, err error)

// RetryConfig controls how chargeWithRetry retries the gateway.
type RetryConfig struct {
	MaxAttempts    int           // total tries, including the first
	AttemptTimeout time.Duration // limit for each single try
	Backoff        time.Duration // wait before the 2nd try; doubles after each try
}

// Config sets up a Processor.
type Config struct {
	MaxInFlight int // most gateway charges running at the same time
	Retry       RetryConfig
}

// payment is one payment in progress or finished, shared by every Pay call
// that uses its IdemKey.
type payment struct {
	done  chan struct{} // closed once txnID and err are set
	txnID string
	err   error
}

// Processor takes payments from many goroutines at once. It charges each
// IdemKey at most once, limits how many charges run at the same time, retries
// temporary gateway failures, and shuts down without losing accepted work.
type Processor struct {
	gw    Gateway
	retry RetryConfig
	sem   chan struct{} // one slot per charge allowed to run at once

	mu       sync.Mutex
	payments map[string]*payment // by IdemKey
	closed   bool
	wg       sync.WaitGroup // one per process goroutine

	// ctx is the lifetime of the charges themselves. It is cancelled only by
	// Shutdown, never by a caller of Pay.
	ctx    context.Context
	cancel context.CancelFunc

	naive map[string]string // used only by PayNaive: IdemKey -> txnID
}

// New returns a Processor that charges payments through gw.
func New(gw Gateway, cfg Config) *Processor {
	ctx, cancel := context.WithCancel(context.Background())
	return &Processor{
		gw:       gw,
		retry:    cfg.Retry,
		sem:      make(chan struct{}, cfg.MaxInFlight),
		payments: make(map[string]*payment),
		ctx:      ctx,
		cancel:   cancel,
		naive:    make(map[string]string),
	}
}

// ---------------------------------------------------------------------------
// Stage 1: the obvious idempotency check. Write it, then watch it fail.
// ---------------------------------------------------------------------------

// PayNaive charges req once per IdemKey: if the key has been paid it returns
// the saved transaction ID, otherwise it charges and saves the ID. It holds
// p.mu only to read and write p.naive. It is deliberately broken.
func (p *Processor) PayNaive(ctx context.Context, req Request) (string, error) {
	// TODO: lock, look up req.IdemKey in p.naive, unlock; return it if found

	p.mu.Lock()
	if txnID, ok := p.naive[req.IdemKey]; ok {
		p.mu.Unlock()
		return txnID, nil
	}
	p.mu.Unlock()

	// TODO: otherwise charge with p.gw (no lock held), then lock, save, unlock
	txnID, err := p.gw(ctx, req)
	if err != nil {
		return "", err
	}
	p.mu.Lock()
	p.naive[req.IdemKey] = txnID
	p.mu.Unlock()

	return txnID, nil
}

// ---------------------------------------------------------------------------
// Stage 2: retries with a timeout on each try.
// ---------------------------------------------------------------------------

// chargeWithRetry calls gw up to cfg.MaxAttempts times. Each try gets its own
// timeout of cfg.AttemptTimeout. It tries again only after ErrTransient or a
// try that timed out, waiting cfg.Backoff before the 2nd try, twice that
// before the 3rd, and so on. Any other error (like ErrDeclined) is returned at
// once. If ctx itself is cancelled, it stops at once and returns ctx.Err(),
// even in the middle of a wait. After the last failed try it returns that
// try's error.
func chargeWithRetry(ctx context.Context, gw Gateway, req Request, cfg RetryConfig) (string, error) {
	var err error
	var txnID string
	wait := cfg.Backoff
	for attempt := 1; attempt <= cfg.MaxAttempts; attempt++ {
		actx, cancel := context.WithTimeout(ctx, cfg.AttemptTimeout)
		txnID, err = gw(actx, req)
		cancel()
		if err == nil {
			return txnID, nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if !errors.Is(err, ErrTransient) && !errors.Is(err, context.DeadlineExceeded) {
			return "", err
		}
		if attempt == cfg.MaxAttempts {
			break
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return "", ctx.Err()
		}
		wait *= 2
	}

	return "", err
}

// ---------------------------------------------------------------------------
// Stage 3: idempotent payments, run by the processor, not by the caller.
// ---------------------------------------------------------------------------

// Pay charges req and returns its transaction ID. However many times and from
// however many goroutines a key is paid, the gateway charges it at most once,
// and every caller gets the same result. A decline is remembered; any other
// failure is forgotten so the client can try again.
//
// The charge runs in a goroutine owned by the processor. ctx only limits how
// long this caller waits: if it is cancelled, Pay returns ctx.Err() and the
// charge carries on.
//
// Pay returns ErrClosed once Shutdown has been called.
func (p *Processor) Pay(ctx context.Context, req Request) (string, error) {

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return "", ErrClosed
	}

	if pay, ok := p.payments[req.IdemKey]; ok {
		p.mu.Unlock()
		select {
		case <-pay.done:
			return pay.txnID, pay.err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}

	//No entry in the payments
	pay := &payment{done: make(chan struct{})}
	p.payments[req.IdemKey] = pay
	p.wg.Add(1)

	p.mu.Unlock()

	go p.process(req, pay)

	select {
	case <-pay.done:
		return pay.txnID, pay.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// process charges req and publishes the result on pay. Pay starts it in its
// own goroutine. It waits for a free slot in p.sem first, and gives up if
// p.ctx is cancelled while waiting.
func (p *Processor) process(req Request, pay *payment) {
	defer p.wg.Done()

	select {
	case p.sem <- struct{}{}:
		pay.txnID, pay.err = chargeWithRetry(p.ctx, p.gw, req, p.retry)
		<-p.sem
	case <-p.ctx.Done():
		pay.err = p.ctx.Err()
	}

	if pay.err != nil && !errors.Is(pay.err, ErrDeclined) {
		p.mu.Lock()
		delete(p.payments, req.IdemKey)
		p.mu.Unlock()
	}

	close(pay.done)
}

// ---------------------------------------------------------------------------
// Stage 4: graceful shutdown.
// ---------------------------------------------------------------------------

// Shutdown stops new payments and waits for the ones already accepted. If ctx
// ends first, it cancels the charges still running, waits for them to stop,
// and returns ctx.Err(). Calling it more than once is safe.
func (p *Processor) Shutdown(ctx context.Context) error {
	// Lock the front door: Pay returns ErrClosed from now on.
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()

	// wg.Wait can't be used in a select, so turn "everyone finished" into a
	// channel being closed.
	done := make(chan struct{})
	go func() {
		p.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		// Every accepted payment finished on its own.
		return nil
	case <-ctx.Done():
		// Out of time: ask the charges still running to stop, then wait until
		// they really have, so none is cut off halfway.
		p.cancel()
		<-done
		return ctx.Err()
	}
}

func main() {
	var charges atomic.Int64
	gw := func(ctx context.Context, req Request) (string, error) {
		n := charges.Add(1)
		select {
		case <-time.After(50 * time.Millisecond): // the bank thinks
			return fmt.Sprintf("txn-%d", n), nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	p := New(gw, Config{
		MaxInFlight: 10,
		Retry:       RetryConfig{MaxAttempts: 3, AttemptTimeout: time.Second, Backoff: 10 * time.Millisecond},
	})

	// A customer double-clicks "Pay": 20 requests with the same key.
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p.Pay(context.Background(), Request{IdemKey: "order-42", Account: "ACC1", Amount: 49_900})
		}()
	}
	wg.Wait()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	fmt.Println("shutdown:", p.Shutdown(ctx))
	fmt.Printf("20 clicks on order-42, customer charged %d time(s)\n", charges.Load())
}
