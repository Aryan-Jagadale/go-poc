package payments

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"drill4/bank"
)

// Compile-time: the real client and the fake must both fit Processor.
var (
	_ = NewProcessor(bank.NewClient("https://bank.example"), Config{})
	_ = NewProcessor(&fakeBank{}, Config{})
)

var cfg = Config{PerTryTimeout: 50 * time.Millisecond, MaxAttempts: 3}

func pay(id string) Payment { return Payment{ID: id, AccountID: "acc-1", Amount: 500} }

// --- Part A: the fake itself ---

func TestFakeFollowsScript(t *testing.T) {
	f := &fakeBank{script: []step{{err: bank.ErrUnavailable}, {err: nil}}}
	ctx := context.Background()

	if _, err := f.Charge(ctx, bank.ChargeRequest{IdempotencyKey: "a", Amount: 1}); !errors.Is(err, bank.ErrUnavailable) {
		t.Fatalf("call 1: err = %v, want ErrUnavailable", err)
	}
	r, err := f.Charge(ctx, bank.ChargeRequest{IdempotencyKey: "a", Amount: 7})
	if err != nil || r.TxnID != "txn-2" || r.Amount != 7 {
		t.Fatalf("call 2: got (%+v, %v), want (txn-2, 7, nil)", r, err)
	}
	if _, err := f.Charge(ctx, bank.ChargeRequest{}); err != nil {
		t.Fatalf("call 3 should repeat the last step (success), got %v", err)
	}
	if f.Calls() != 3 || len(f.Requests()) != 3 {
		t.Fatalf("Calls=%d Requests=%d, want 3 and 3", f.Calls(), len(f.Requests()))
	}
}

func TestFakeHangRespectsContext(t *testing.T) {
	f := &fakeBank{script: []step{{hang: true}}}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := f.Charge(ctx, bank.ChargeRequest{})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("hang step ignored ctx")
	}
}

// --- Part B: Pay with one caller ---

func TestPaySuccessFirstTry(t *testing.T) {
	f := &fakeBank{}
	r, err := NewProcessor(f, cfg).Pay(context.Background(), pay("p1"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if r.TxnID != "txn-1" || r.Attempts != 1 || f.Calls() != 1 {
		t.Fatalf("got %+v with %d bank calls, want txn-1, 1 attempt, 1 call", r, f.Calls())
	}
}

func TestPayDeclinedIsNotRetried(t *testing.T) {
	f := &fakeBank{script: []step{{err: bank.ErrDeclined}}}
	_, err := NewProcessor(f, cfg).Pay(context.Background(), pay("p1"))
	if !errors.Is(err, bank.ErrDeclined) {
		t.Fatalf("err = %v, want errors.Is(err, bank.ErrDeclined)", err)
	}
	if f.Calls() != 1 {
		t.Fatalf("bank calls = %d, want 1 (declined must not retry)", f.Calls())
	}
}

func TestPayRetriesUnavailableThenSucceeds(t *testing.T) {
	f := &fakeBank{script: []step{{err: bank.ErrUnavailable}, {err: bank.ErrUnavailable}, {}}}
	r, err := NewProcessor(f, cfg).Pay(context.Background(), pay("p1"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if r.Attempts != 3 || r.TxnID != "txn-3" {
		t.Fatalf("got %+v, want 3 attempts and txn-3", r)
	}
}

func TestPayGivesUpAfterMaxAttempts(t *testing.T) {
	f := &fakeBank{script: []step{{err: bank.ErrUnavailable}}}
	_, err := NewProcessor(f, cfg).Pay(context.Background(), pay("p1"))
	if !errors.Is(err, bank.ErrUnavailable) {
		t.Fatalf("err = %v, want errors.Is(err, bank.ErrUnavailable)", err)
	}
	if f.Calls() != cfg.MaxAttempts {
		t.Fatalf("bank calls = %d, want %d", f.Calls(), cfg.MaxAttempts)
	}
}

func TestPayPerTryTimeoutIsRetried(t *testing.T) {
	f := &fakeBank{script: []step{{hang: true}, {}}}
	start := time.Now()
	r, err := NewProcessor(f, cfg).Pay(context.Background(), pay("p1"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if r.Attempts != 2 {
		t.Fatalf("attempts = %d, want 2 (first call timed out)", r.Attempts)
	}
	if time.Since(start) > time.Second {
		t.Fatal("per-try timeout not applied")
	}
}

func TestPayStopsWhenCallerCancels(t *testing.T) {
	f := &fakeBank{script: []step{{hang: true}}}
	p := NewProcessor(f, Config{PerTryTimeout: time.Second, MaxAttempts: 5})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := p.Pay(ctx, pay("p1"))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("took %v: Pay kept going after the caller's ctx ended", time.Since(start))
	}
	if f.Calls() != 1 {
		t.Fatalf("bank calls = %d, want 1 (no retries after caller gave up)", f.Calls())
	}
}

func TestPaySendsPaymentIDAsIdempotencyKey(t *testing.T) {
	f := &fakeBank{script: []step{{err: bank.ErrUnavailable}, {}}}
	if _, err := NewProcessor(f, cfg).Pay(context.Background(), Payment{ID: "pay-42", AccountID: "acc-9", Amount: 1234}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for i, req := range f.Requests() {
		if req.IdempotencyKey != "pay-42" || req.AccountID != "acc-9" || req.Amount != 1234 {
			t.Errorf("request %d = %+v, want key pay-42, acc-9, 1234", i+1, req)
		}
	}
}

func TestPayRepeatedIDDoesNotChargeAgain(t *testing.T) {
	f := &fakeBank{}
	p := NewProcessor(f, cfg)
	r1, err1 := p.Pay(context.Background(), pay("p1"))
	r2, err2 := p.Pay(context.Background(), pay("p1"))
	if err1 != nil || err2 != nil {
		t.Fatalf("errors: %v, %v", err1, err2)
	}
	if r1 != r2 || f.Calls() != 1 {
		t.Fatalf("r1=%+v r2=%+v calls=%d, want identical results and 1 call", r1, r2, f.Calls())
	}
}

func TestPayFailedIDCanBeRetriedLater(t *testing.T) {
	f := &fakeBank{script: []step{{err: bank.ErrDeclined}, {}}}
	p := NewProcessor(f, cfg)
	if _, err := p.Pay(context.Background(), pay("p1")); err == nil {
		t.Fatal("first Pay should fail")
	}
	if _, err := p.Pay(context.Background(), pay("p1")); err != nil {
		t.Fatalf("a failed payment must not be cached as done: %v", err)
	}
}

// --- Part C: concurrency (run with -race) ---

func TestPayManyDifferentPaymentsConcurrently(t *testing.T) {
	f := &fakeBank{delay: 5 * time.Millisecond}
	p := NewProcessor(f, Config{PerTryTimeout: time.Second, MaxAttempts: 3})

	const n = 50
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := p.Pay(context.Background(), pay(fmt.Sprintf("p%d", i))); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("unexpected error: %v", err)
	}
	if f.Calls() != n {
		t.Fatalf("bank calls = %d, want %d", f.Calls(), n)
	}
}

func TestPaySameIDConcurrentlyChargesOnce(t *testing.T) {
	f := &fakeBank{delay: 30 * time.Millisecond}
	p := NewProcessor(f, Config{PerTryTimeout: time.Second, MaxAttempts: 3})

	const n = 20
	var wg sync.WaitGroup
	results := make([]Result, n)
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = p.Pay(context.Background(), pay("same"))
		}()
	}
	wg.Wait()

	if f.Calls() != 1 {
		t.Fatalf("bank calls = %d, want 1 (double charge!)", f.Calls())
	}
	for i := range n {
		if errs[i] != nil || results[i] != results[0] {
			t.Fatalf("caller %d got (%+v, %v), want (%+v, nil)", i, results[i], errs[i], results[0])
		}
	}
}
