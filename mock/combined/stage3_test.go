package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ---------- idempotencyMap ----------

func TestStage3_IdempotencyFirstCallRunsFn(t *testing.T) {
	m := newIdempotencyMap()
	var runs atomic.Int64
	result := m.Do("k1", func() Result {
		runs.Add(1)
		return Result{Status: "success"}
	})
	if result.Status != "success" || result.Err != nil {
		t.Fatalf("want success/nil, got %s/%v", result.Status, result.Err)
	}
	if runs.Load() != 1 {
		t.Fatalf("fn should run once, ran %d", runs.Load())
	}
}

func TestStage3_IdempotencyDuplicateInProgressWaits(t *testing.T) {
	m := newIdempotencyMap()
	var runs atomic.Int64
	release := make(chan struct{})

	// first call: blocks inside fn
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		m.Do("k1", func() Result {
			runs.Add(1)
			<-release
			return Result{Status: "success"}
		})
	}()

	time.Sleep(50 * time.Millisecond) // let leader start

	// 10 duplicates arrive while fn is running
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := m.Do("k1", func() Result {
				runs.Add(1)
				return Result{Status: "should-never-run"}
			})
			if r.Status != "success" {
				t.Errorf("waiter got %s, want success", r.Status)
			}
		}()
	}

	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()

	if n := runs.Load(); n != 1 {
		t.Fatalf("fn ran %d times, want exactly 1", n)
	}
}

func TestStage3_IdempotencyDuplicateAfterCompletionReturnsStored(t *testing.T) {
	m := newIdempotencyMap()
	var runs atomic.Int64
	boom := errors.New("charge declined")
	m.Do("k1", func() Result {
		runs.Add(1)
		return Result{Status: "declined", Err: boom}
	})

	// call again with the same key: must get stored result, fn must not run
	r := m.Do("k1", func() Result {
		runs.Add(1)
		return Result{Status: "should-never-run"}
	})
	if r.Status != "declined" || !errors.Is(r.Err, boom) {
		t.Fatalf("duplicate after completion: got (%s, %v), want (declined, %v)", r.Status, r.Err, boom)
	}
	if runs.Load() != 1 {
		t.Fatalf("fn ran %d times, want 1", runs.Load())
	}
}

func TestStage3_IdempotencyDifferentKeysAreIndependent(t *testing.T) {
	m := newIdempotencyMap()
	var runs atomic.Int64
	for i := 0; i < 5; i++ {
		m.Do(fmt.Sprintf("k%d", i), func() Result {
			runs.Add(1)
			return Result{Status: "ok"}
		})
	}
	if runs.Load() != 5 {
		t.Fatalf("5 different keys: fn ran %d times, want 5", runs.Load())
	}
}

// ---------- chargeWithRetry ----------

func TestStage3_ChargeSucceedsFirstTry(t *testing.T) {
	err := chargeWithRetry(context.Background(), testPayment, func(ctx context.Context, p Payment) error {
		return nil
	}, 3)
	if err != nil {
		t.Fatalf("want nil, got %v", err)
	}
}

func TestStage3_ChargeRetriesTransientThenSucceeds(t *testing.T) {
	var attempts atomic.Int64
	err := chargeWithRetry(context.Background(), testPayment, func(ctx context.Context, p Payment) error {
		if attempts.Add(1) < 3 {
			return fmt.Errorf("bank timeout: %w", ErrTransient)
		}
		return nil
	}, 3)
	if err != nil {
		t.Fatalf("want nil after 3rd attempt, got %v", err)
	}
	if attempts.Load() != 3 {
		t.Fatalf("want 3 attempts, got %d", attempts.Load())
	}
}

func TestStage3_ChargeFailsAfterMaxAttempts(t *testing.T) {
	var attempts atomic.Int64
	err := chargeWithRetry(context.Background(), testPayment, func(ctx context.Context, p Payment) error {
		attempts.Add(1)
		return fmt.Errorf("bank timeout: %w", ErrTransient)
	}, 3)
	if !errors.Is(err, ErrTransient) {
		t.Fatalf("want ErrTransient after exhausting retries, got %v", err)
	}
	if attempts.Load() != 3 {
		t.Fatalf("want exactly 3 attempts, got %d", attempts.Load())
	}
}

func TestStage3_ChargePermanentErrorStopsImmediately(t *testing.T) {
	var attempts atomic.Int64
	err := chargeWithRetry(context.Background(), testPayment, func(ctx context.Context, p Payment) error {
		attempts.Add(1)
		return fmt.Errorf("bad card: %w", ErrDeclined)
	}, 3)
	if !errors.Is(err, ErrDeclined) {
		t.Fatalf("want ErrDeclined, got %v", err)
	}
	if attempts.Load() != 1 {
		t.Fatalf("permanent error must stop after 1 attempt, got %d", attempts.Load())
	}
}

func TestStage3_ChargeRespectsCtxDuringBackoff(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var attempts atomic.Int64
	// cancel after first attempt's backoff starts
	charge := func(ctx context.Context, p Payment) error {
		if attempts.Add(1) == 1 {
			go func() {
				time.Sleep(30 * time.Millisecond) // let the backoff select start
				cancel()
			}()
		}
		return fmt.Errorf("timeout: %w", ErrTransient)
	}
	start := time.Now()
	err := chargeWithRetry(ctx, testPayment, charge, 3)
	elapsed := time.Since(start)

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
	if elapsed > 200*time.Millisecond {
		t.Fatalf("should stop during backoff, took %v", elapsed)
	}
	defer cancel() // ensure cancel is called even if test fails
}

func TestStage3_ChargeExponentialBackoffTiming(t *testing.T) {
	var timestamps []time.Time
	var mu sync.Mutex
	err := chargeWithRetry(context.Background(), testPayment, func(ctx context.Context, p Payment) error {
		mu.Lock()
		timestamps = append(timestamps, time.Now())
		mu.Unlock()
		return fmt.Errorf("fail: %w", ErrTransient)
	}, 3)
	if !errors.Is(err, ErrTransient) {
		t.Fatalf("want ErrTransient, got %v", err)
	}
	if len(timestamps) != 3 {
		t.Fatalf("want 3 timestamps, got %d", len(timestamps))
	}
	// gap 1: ~100ms (baseRetryDelay * 2^0)
	gap1 := timestamps[1].Sub(timestamps[0])
	if gap1 < 80*time.Millisecond || gap1 > 250*time.Millisecond {
		t.Fatalf("gap between attempt 1 and 2: %v, want ~100ms", gap1)
	}
	// gap 2: ~200ms (baseRetryDelay * 2^1)
	gap2 := timestamps[2].Sub(timestamps[1])
	if gap2 < 160*time.Millisecond || gap2 > 450*time.Millisecond {
		t.Fatalf("gap between attempt 2 and 3: %v, want ~200ms", gap2)
	}
}

// ---------- Ledger ----------

func TestStage3_LedgerBasicTransfer(t *testing.T) {
	l := NewLedger()
	l.Credit("alice", 1000)
	if err := l.Transfer("alice", "bob", 300); err != nil {
		t.Fatal(err)
	}
	if b := l.Balance("alice"); b != 700 {
		t.Fatalf("alice: want 700, got %d", b)
	}
	if b := l.Balance("bob"); b != 300 {
		t.Fatalf("bob: want 300, got %d", b)
	}
}

func TestStage3_LedgerInsufficientFunds(t *testing.T) {
	l := NewLedger()
	l.Credit("alice", 100)
	err := l.Transfer("alice", "bob", 200)
	if !errors.Is(err, errInsufficientFunds) {
		t.Fatalf("want errInsufficientFunds, got %v", err)
	}
	if b := l.Balance("alice"); b != 100 {
		t.Fatalf("alice should still have 100, got %d", b)
	}
	if b := l.Balance("bob"); b != 0 {
		t.Fatalf("bob should still have 0, got %d", b)
	}
}

func TestStage3_LedgerConcurrentOppositeTransfersNoDeadlock(t *testing.T) {
	l := NewLedger()
	l.Credit("A", 1_000_000)
	l.Credit("B", 1_000_000)

	done := make(chan struct{})
	go func() {
		var wg sync.WaitGroup
		for i := 0; i < 1000; i++ {
			wg.Add(2)
			go func() { defer wg.Done(); l.Transfer("A", "B", 1) }()
			go func() { defer wg.Done(); l.Transfer("B", "A", 1) }()
		}
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		// no deadlock
	case <-time.After(5 * time.Second):
		t.Fatal("DEADLOCK: 1000 concurrent A→B and B→A transfers did not finish in 5s")
	}

	// every transfer is 1: 1000 each way, so net change is 0
	if b := l.Balance("A"); b != 1_000_000 {
		t.Fatalf("A: want 1000000, got %d", b)
	}
	if b := l.Balance("B"); b != 1_000_000 {
		t.Fatalf("B: want 1000000, got %d", b)
	}
}

func TestStage3_LedgerConcurrentTransfersCorrectTotals(t *testing.T) {
	l := NewLedger()
	l.Credit("customer", 100_000)

	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			l.Transfer("customer", fmt.Sprintf("merchant-%d", i%10), 10)
		}(i)
	}
	wg.Wait()

	// 100 transfers of 10 = 1000 out
	if b := l.Balance("customer"); b != 99_000 {
		t.Fatalf("customer: want 99000, got %d", b)
	}
	total := int64(0)
	for i := 0; i < 10; i++ {
		total += l.Balance(fmt.Sprintf("merchant-%d", i))
	}
	if total != 1000 {
		t.Fatalf("total across merchants: want 1000, got %d", total)
	}
}

// ---------- integration: processPayment with Stage 3 ----------

func TestStage3_DuplicatePaymentNoDoubleCharge(t *testing.T) {
	var charges atomic.Int64
	svc := NewService(Config{
		Fraud:  func(ctx context.Context, p Payment) error { return nil },
		KYC:    func(ctx context.Context, p Payment) error { return nil },
		Charge: func(ctx context.Context, p Payment) error { charges.Add(1); return nil },
		LoadConfig: func(ctx context.Context, id string) (MerchantConfig, error) {
			return MerchantConfig{MerchantID: id, Enabled: true, MaxAmount: 1000}, nil
		},
	})

	p := Payment{MerchantID: "m1", Amount: 50, IdempotencyKey: "dup-key"}
	for i := 0; i < 10; i++ {
		if err := svc.processPayment(context.Background(), p); err != nil {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if n := charges.Load(); n != 1 {
		t.Fatalf("same idempotency key charged %d times, want exactly 1", n)
	}
	if b := svc.ledger.Balance("m1"); b != 50 {
		t.Fatalf("merchant got %d, want 50 (one charge)", b)
	}
}

func TestStage3_ConcurrentDuplicatesOneCharge(t *testing.T) {
	var charges atomic.Int64
	release := make(chan struct{})
	svc := NewService(Config{
		Fraud: func(ctx context.Context, p Payment) error { return nil },
		KYC:   func(ctx context.Context, p Payment) error { return nil },
		Charge: func(ctx context.Context, p Payment) error {
			charges.Add(1)
			<-release // hold open so duplicates pile up
			return nil
		},
		LoadConfig: func(ctx context.Context, id string) (MerchantConfig, error) {
			return MerchantConfig{MerchantID: id, Enabled: true, MaxAmount: 1000}, nil
		},
	})

	p := Payment{MerchantID: "m1", Amount: 25, IdempotencyKey: "race-key"}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := svc.processPayment(context.Background(), p); err != nil {
				t.Errorf("got %v, want nil", err)
			}
		}()
	}
	time.Sleep(100 * time.Millisecond) // let them all pile up
	close(release)
	wg.Wait()

	if n := charges.Load(); n != 1 {
		t.Fatalf("20 concurrent duplicates: %d charges, want 1", n)
	}
}

func TestStage3_FailedChargeGoesToDLQ(t *testing.T) {
	svc := NewService(Config{
		Fraud: func(ctx context.Context, p Payment) error { return nil },
		KYC:   func(ctx context.Context, p Payment) error { return nil },
		Charge: func(ctx context.Context, p Payment) error {
			return fmt.Errorf("bank down: %w", ErrTransient)
		},
		MaxRetries: 2,
		LoadConfig: func(ctx context.Context, id string) (MerchantConfig, error) {
			return MerchantConfig{MerchantID: id, Enabled: true, MaxAmount: 1000}, nil
		},
	})

	p := Payment{MerchantID: "m1", Amount: 77, IdempotencyKey: "dlq-key"}
	err := svc.processPayment(context.Background(), p)
	if !errors.Is(err, ErrTransient) {
		t.Fatalf("want ErrTransient, got %v", err)
	}
	items := svc.dlq.Items()
	if len(items) != 1 || items[0].IdempotencyKey != "dlq-key" {
		t.Fatalf("DLQ should have the failed payment, got %v", items)
	}
}
