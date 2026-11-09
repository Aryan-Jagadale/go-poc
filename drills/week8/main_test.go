package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// checkNoLeak records the goroutine count and, at test cleanup, waits up to 1s
// for it to drop back to that baseline.
func checkNoLeak(t *testing.T) {
	t.Helper()
	before := runtime.NumGoroutine()
	t.Cleanup(func() {
		deadline := time.Now().Add(time.Second)
		for {
			after := runtime.NumGoroutine()
			if after <= before {
				return
			}
			if time.Now().After(deadline) {
				buf := make([]byte, 1<<16)
				n := runtime.Stack(buf, true)
				t.Fatalf("goroutine leak: before=%d after=%d\n%s", before, after, buf[:n])
			}
			time.Sleep(10 * time.Millisecond)
		}
	})
}

// runWithin runs f and fails the test with a goroutine dump if it does not
// finish within d. Used to turn a hang into a readable failure.
func runWithin(t *testing.T, d time.Duration, f func()) {
	t.Helper()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		f()
	}()
	select {
	case <-finished:
	case <-time.After(d):
		buf := make([]byte, 1<<20)
		n := runtime.Stack(buf, true)
		t.Fatalf("did not finish within %v: HANG\n%s", d, buf[:n])
	}
}

// together starts n goroutines, releases them at the same moment, and waits
// for all of them to finish.
func together(n int, f func(i int)) {
	var wg sync.WaitGroup
	gate := make(chan struct{})
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-gate
			f(i)
		}()
	}
	close(gate)
	wg.Wait()
}

// waitFor polls cond every millisecond and fails the test if it is not true
// within d.
func waitFor(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %v waiting for %s", d, what)
		}
		time.Sleep(time.Millisecond)
	}
}

// fakeBank is a gateway for tests. It counts charges, per key and in total,
// and tracks how many run at the same time.
type fakeBank struct {
	// delay is how long the nth charge (1-based) takes. nil means instant.
	delay func(n int64) time.Duration
	// fail is the error for the nth charge, or nil for success. nil means
	// every charge succeeds.
	fail func(n int64) error

	calls       atomic.Int64
	inFlight    atomic.Int64
	maxInFlight atomic.Int64

	mu    sync.Mutex
	byKey map[string]int
}

func (b *fakeBank) charge(ctx context.Context, req Request) (string, error) {
	n := b.calls.Add(1)
	b.mu.Lock()
	if b.byKey == nil {
		b.byKey = make(map[string]int)
	}
	b.byKey[req.IdemKey]++
	b.mu.Unlock()

	cur := b.inFlight.Add(1)
	defer b.inFlight.Add(-1)
	for {
		m := b.maxInFlight.Load()
		if cur <= m || b.maxInFlight.CompareAndSwap(m, cur) {
			break
		}
	}

	if b.delay != nil {
		select {
		case <-time.After(b.delay(n)):
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if b.fail != nil {
		if err := b.fail(n); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("txn-%s-%d", req.IdemKey, n), nil
}

func always(d time.Duration) func(int64) time.Duration {
	return func(int64) time.Duration { return d }
}

var fastRetry = RetryConfig{MaxAttempts: 3, AttemptTimeout: 50 * time.Millisecond, Backoff: 10 * time.Millisecond}

func newTestProcessor(b *fakeBank, maxInFlight int) *Processor {
	return New(b.charge, Config{MaxInFlight: maxInFlight, Retry: fastRetry})
}

func req(key string) Request {
	return Request{IdemKey: key, Account: "ACC1", Amount: 49_900}
}

func requireDemo(t *testing.T) {
	t.Helper()
	if os.Getenv("DRILL_DEMO") == "" {
		t.Skip("demo of a deliberately broken version; run with DRILL_DEMO=1")
	}
}

// ---------------------------------------------------------------------------
// Demo of the broken stage. Skipped unless DRILL_DEMO=1 is set.
// ---------------------------------------------------------------------------

func TestDemo_Stage1_DoubleCharge(t *testing.T) {
	requireDemo(t)
	b := &fakeBank{delay: always(50 * time.Millisecond)}
	p := newTestProcessor(b, 100)

	together(50, func(int) { p.PayNaive(context.Background(), req("order-42")) })

	if n := b.calls.Load(); n != 1 {
		t.Fatalf("a customer clicked Pay 50 times at once and was charged %d times, want 1", n)
	}
}

// ---------------------------------------------------------------------------
// Stage 2: chargeWithRetry
// ---------------------------------------------------------------------------

func TestRetry_FirstTrySucceeds(t *testing.T) {
	checkNoLeak(t)
	b := &fakeBank{}
	txn, err := chargeWithRetry(context.Background(), b.charge, req("k"), fastRetry)
	if err != nil || txn == "" {
		t.Fatalf("got %q, %v; want a transaction ID and nil", txn, err)
	}
	if n := b.calls.Load(); n != 1 {
		t.Fatalf("gateway called %d times, want 1", n)
	}
}

func TestRetry_TransientIsRetried(t *testing.T) {
	checkNoLeak(t)
	b := &fakeBank{fail: func(n int64) error {
		if n < 3 {
			return ErrTransient
		}
		return nil
	}}
	txn, err := chargeWithRetry(context.Background(), b.charge, req("k"), fastRetry)
	if err != nil || txn == "" {
		t.Fatalf("got %q, %v; want the 3rd try to succeed", txn, err)
	}
	if n := b.calls.Load(); n != 3 {
		t.Fatalf("gateway called %d times, want 3", n)
	}
}

func TestRetry_GivesUpAfterMaxAttempts(t *testing.T) {
	checkNoLeak(t)
	b := &fakeBank{fail: func(int64) error { return ErrTransient }}
	_, err := chargeWithRetry(context.Background(), b.charge, req("k"), fastRetry)
	if !errors.Is(err, ErrTransient) {
		t.Fatalf("err = %v, want ErrTransient from the last try", err)
	}
	if n := b.calls.Load(); n != 3 {
		t.Fatalf("gateway called %d times, want MaxAttempts = 3", n)
	}
}

func TestRetry_DeclineIsNotRetried(t *testing.T) {
	checkNoLeak(t)
	b := &fakeBank{fail: func(int64) error { return ErrDeclined }}
	_, err := chargeWithRetry(context.Background(), b.charge, req("k"), fastRetry)
	if !errors.Is(err, ErrDeclined) {
		t.Fatalf("err = %v, want ErrDeclined", err)
	}
	if n := b.calls.Load(); n != 1 {
		t.Fatalf("gateway called %d times for a decline, want 1: retrying won't change the bank's mind", n)
	}
}

func TestRetry_TimedOutTryIsRetried(t *testing.T) {
	checkNoLeak(t)
	// The first try hangs; the second answers at once.
	b := &fakeBank{delay: func(n int64) time.Duration {
		if n == 1 {
			return time.Hour
		}
		return 0
	}}
	var txn string
	var err error
	runWithin(t, time.Second, func() {
		txn, err = chargeWithRetry(context.Background(), b.charge, req("k"), fastRetry)
	})
	if err != nil || txn == "" {
		t.Fatalf("got %q, %v; want the first try to time out after AttemptTimeout and the second to succeed", txn, err)
	}
	if n := b.calls.Load(); n != 2 {
		t.Fatalf("gateway called %d times, want 2", n)
	}
}

func TestRetry_EachTryHasItsOwnTimeout(t *testing.T) {
	checkNoLeak(t)
	// Each try takes 40ms, under the 50ms AttemptTimeout. All three together
	// take far longer than 50ms.
	b := &fakeBank{
		delay: always(40 * time.Millisecond),
		fail: func(n int64) error {
			if n < 3 {
				return ErrTransient
			}
			return nil
		},
	}
	txn, err := chargeWithRetry(context.Background(), b.charge, req("k"), fastRetry)
	if err != nil || txn == "" {
		t.Fatalf("got %q, %v; want success on the 3rd try: AttemptTimeout is per try, not for the whole call", txn, err)
	}
}

func TestRetry_BackoffDoubles(t *testing.T) {
	checkNoLeak(t)
	b := &fakeBank{fail: func(int64) error { return ErrTransient }}
	cfg := RetryConfig{MaxAttempts: 3, AttemptTimeout: time.Second, Backoff: 30 * time.Millisecond}

	begin := time.Now()
	chargeWithRetry(context.Background(), b.charge, req("k"), cfg)
	d := time.Since(begin)

	// Waits are 30ms before try 2 and 60ms before try 3: 90ms in all.
	if d < 85*time.Millisecond {
		t.Fatalf("3 tries took %v, want about 90ms (30ms, then 60ms): back off between tries", d)
	}
	if d > 170*time.Millisecond {
		t.Fatalf("3 tries took %v, want about 90ms: don't wait after the last try", d)
	}
}

func TestRetry_StopsWhenCancelledDuringBackoff(t *testing.T) {
	checkNoLeak(t)
	b := &fakeBank{fail: func(int64) error { return ErrTransient }}
	cfg := RetryConfig{MaxAttempts: 3, AttemptTimeout: time.Second, Backoff: time.Hour}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)

	var err error
	runWithin(t, time.Second, func() {
		_, err = chargeWithRetry(ctx, b.charge, req("k"), cfg)
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if n := b.calls.Load(); n != 1 {
		t.Fatalf("gateway called %d times, want 1", n)
	}
}

func TestRetry_ParentTimeoutIsNotRetried(t *testing.T) {
	checkNoLeak(t)
	b := &fakeBank{delay: always(time.Hour)}
	cfg := RetryConfig{MaxAttempts: 3, AttemptTimeout: time.Second, Backoff: 0}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()

	var err error
	runWithin(t, 3*time.Second, func() {
		_, err = chargeWithRetry(ctx, b.charge, req("k"), cfg)
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
	if n := b.calls.Load(); n != 1 {
		t.Fatalf("gateway called %d times, want 1: the caller's own deadline passed, so stop instead of retrying", n)
	}
}

// ---------------------------------------------------------------------------
// Stage 3: Pay
// ---------------------------------------------------------------------------

func TestPay_Single(t *testing.T) {
	checkNoLeak(t)
	b := &fakeBank{}
	p := newTestProcessor(b, 10)
	txn, err := p.Pay(context.Background(), req("order-1"))
	if err != nil || txn == "" {
		t.Fatalf("Pay = %q, %v; want a transaction ID and nil", txn, err)
	}
	if n := b.calls.Load(); n != 1 {
		t.Fatalf("gateway called %d times, want 1", n)
	}
}

func TestPay_DuplicatesChargeOnce(t *testing.T) {
	checkNoLeak(t)
	b := &fakeBank{delay: always(50 * time.Millisecond)}
	p := newTestProcessor(b, 10)
	p.retry.AttemptTimeout = time.Second
	txns := make([]string, 100)
	errs := make([]error, 100)

	runWithin(t, 3*time.Second, func() {
		together(100, func(i int) { txns[i], errs[i] = p.Pay(context.Background(), req("order-42")) })
	})

	if n := b.calls.Load(); n != 1 {
		t.Fatalf("100 clicks on order-42 at once charged the customer %d times, want 1", n)
	}
	for i := range 100 {
		if errs[i] != nil || txns[i] != txns[0] || txns[0] == "" {
			t.Fatalf("caller %d got %q, %v; caller 0 got %q: every caller must get the same transaction ID", i, txns[i], errs[i], txns[0])
		}
	}
}

func TestPay_RepeatAfterSuccess(t *testing.T) {
	checkNoLeak(t)
	b := &fakeBank{}
	p := newTestProcessor(b, 10)
	first, _ := p.Pay(context.Background(), req("order-1"))
	second, err := p.Pay(context.Background(), req("order-1"))
	if err != nil || second != first {
		t.Fatalf("second Pay = %q, %v; want the first one's %q", second, err, first)
	}
	if n := b.calls.Load(); n != 1 {
		t.Fatalf("paying order-1 twice charged %d times, want 1: a success is remembered", n)
	}
}

func TestPay_DifferentKeysInParallel(t *testing.T) {
	checkNoLeak(t)
	b := &fakeBank{delay: always(50 * time.Millisecond)}
	p := newTestProcessor(b, 10)
	p.retry.AttemptTimeout = time.Second

	begin := time.Now()
	runWithin(t, 3*time.Second, func() {
		together(10, func(i int) { p.Pay(context.Background(), req(fmt.Sprintf("order-%d", i))) })
	})
	if n := b.calls.Load(); n != 10 {
		t.Fatalf("10 different orders caused %d charges, want 10", n)
	}
	if d := time.Since(begin); d > 200*time.Millisecond {
		t.Fatalf("10 different orders took %v, want about 50ms: different keys must not wait for each other", d)
	}
}

func TestPay_LimitsChargesInFlight(t *testing.T) {
	checkNoLeak(t)
	b := &fakeBank{delay: always(20 * time.Millisecond)}
	p := newTestProcessor(b, 3)

	runWithin(t, 3*time.Second, func() {
		together(20, func(i int) { p.Pay(context.Background(), req(fmt.Sprintf("order-%d", i))) })
	})
	if n := b.calls.Load(); n != 20 {
		t.Fatalf("20 orders caused %d charges, want 20", n)
	}
	if m := b.maxInFlight.Load(); m > 3 {
		t.Fatalf("%d charges ran at the same time, want at most MaxInFlight = 3", m)
	}
}

func TestPay_DeclineIsRemembered(t *testing.T) {
	checkNoLeak(t)
	b := &fakeBank{fail: func(int64) error { return ErrDeclined }}
	p := newTestProcessor(b, 10)
	for i := range 3 {
		if _, err := p.Pay(context.Background(), req("order-1")); !errors.Is(err, ErrDeclined) {
			t.Fatalf("Pay #%d err = %v, want ErrDeclined", i+1, err)
		}
	}
	if n := b.calls.Load(); n != 1 {
		t.Fatalf("gateway called %d times, want 1: a decline is final, so remember it", n)
	}
}

func TestPay_TransientFailureIsForgotten(t *testing.T) {
	checkNoLeak(t)
	b := &fakeBank{fail: func(n int64) error {
		if n == 1 {
			return ErrTransient
		}
		return nil
	}}
	p := New(b.charge, Config{MaxInFlight: 10, Retry: RetryConfig{MaxAttempts: 1, AttemptTimeout: time.Second}})

	if _, err := p.Pay(context.Background(), req("order-1")); !errors.Is(err, ErrTransient) {
		t.Fatalf("first Pay err = %v, want ErrTransient", err)
	}
	if txn, err := p.Pay(context.Background(), req("order-1")); err != nil || txn == "" {
		t.Fatalf("retry after a temporary failure = %q, %v; want a fresh charge that succeeds", txn, err)
	}
}

func TestPay_CallerTimeoutDoesNotCancelCharge(t *testing.T) {
	checkNoLeak(t)
	b := &fakeBank{delay: always(100 * time.Millisecond)}
	p := newTestProcessor(b, 10)
	p.retry.AttemptTimeout = time.Second

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	begin := time.Now()
	_, err := p.Pay(ctx, req("order-1"))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Pay with a 20ms deadline err = %v, want context.DeadlineExceeded", err)
	}
	if d := time.Since(begin); d > 80*time.Millisecond {
		t.Fatalf("Pay with a 20ms deadline returned after %v: stop waiting when the caller's ctx ends", d)
	}

	txn, err := p.Pay(context.Background(), req("order-1"))
	if err != nil || txn == "" {
		t.Fatalf("client retried after its timeout and got %q, %v; want the original charge's transaction ID", txn, err)
	}
	if n := b.calls.Load(); n != 1 {
		t.Fatalf("gateway called %d times, want 1: the caller giving up must not cancel the charge", n)
	}
}

func TestPay_Stress(t *testing.T) {
	checkNoLeak(t)
	b := &fakeBank{}
	p := newTestProcessor(b, 8)
	var mu sync.Mutex
	seen := make(map[string]string) // key -> txn
	var wrong atomic.Int64

	runWithin(t, 20*time.Second, func() {
		together(50, func(i int) {
			for j := range 100 {
				key := fmt.Sprintf("order-%d", (i+j)%30)
				txn, err := p.Pay(context.Background(), req(key))
				if err != nil {
					wrong.Add(1)
					continue
				}
				mu.Lock()
				if old, ok := seen[key]; ok && old != txn {
					wrong.Add(1)
				}
				seen[key] = txn
				mu.Unlock()
			}
		})
	})

	if n := wrong.Load(); n != 0 {
		t.Fatalf("%d of 5000 Pays failed or got a different transaction ID for the same key", n)
	}
	for key, n := range b.byKey {
		if n != 1 {
			t.Fatalf("%s was charged %d times, want 1", key, n)
		}
	}
}

// ---------------------------------------------------------------------------
// Stage 4: Shutdown
// ---------------------------------------------------------------------------

func TestShutdown_RejectsNewPays(t *testing.T) {
	checkNoLeak(t)
	b := &fakeBank{}
	p := newTestProcessor(b, 10)
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown = %v, want nil", err)
	}
	if _, err := p.Pay(context.Background(), req("order-1")); !errors.Is(err, ErrClosed) {
		t.Fatalf("Pay after Shutdown err = %v, want ErrClosed", err)
	}
	if n := b.calls.Load(); n != 0 {
		t.Fatalf("gateway called %d times after Shutdown, want 0", n)
	}
}

func TestShutdown_WaitsForAcceptedPayments(t *testing.T) {
	checkNoLeak(t)
	b := &fakeBank{delay: always(100 * time.Millisecond)}
	p := newTestProcessor(b, 10)
	p.retry.AttemptTimeout = time.Second

	type result struct {
		txn string
		err error
	}
	got := make(chan result, 1)
	go func() {
		txn, err := p.Pay(context.Background(), req("order-1"))
		got <- result{txn, err}
	}()
	waitFor(t, time.Second, "the charge to start", func() bool { return b.calls.Load() == 1 })

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	begin := time.Now()
	if err := p.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown = %v, want nil", err)
	}
	if d := time.Since(begin); d < 50*time.Millisecond {
		t.Fatalf("Shutdown returned after %v while a 100ms charge was running: wait for it", d)
	}
	if r := <-got; r.err != nil || r.txn == "" {
		t.Fatalf("the accepted payment got %q, %v; want it to finish normally", r.txn, r.err)
	}
}

func TestShutdown_DeadlineCancelsThenWaits(t *testing.T) {
	checkNoLeak(t)
	var cleanedUp atomic.Bool
	started := make(chan struct{})
	gw := func(ctx context.Context, req Request) (string, error) {
		close(started)
		<-ctx.Done()
		time.Sleep(50 * time.Millisecond) // tell the bank to void the charge
		cleanedUp.Store(true)
		return "", ctx.Err()
	}
	p := New(gw, Config{MaxInFlight: 10, Retry: RetryConfig{MaxAttempts: 3, AttemptTimeout: time.Hour}})

	payErr := make(chan error, 1)
	go func() {
		_, err := p.Pay(context.Background(), req("order-1"))
		payErr <- err
	}()
	select {
	case <-started:
	case err := <-payErr:
		t.Fatalf("Pay returned %v before the charge started", err)
	case <-time.After(time.Second):
		t.Fatal("the charge never started")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	var err error
	runWithin(t, 2*time.Second, func() { err = p.Shutdown(ctx) })

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Shutdown = %v, want context.DeadlineExceeded", err)
	}
	if !cleanedUp.Load() {
		t.Fatal("Shutdown returned before the cancelled charge finished cleaning up: cancel, then still wait")
	}
	select {
	case err := <-payErr:
		if err == nil {
			t.Fatal("the cancelled payment reported success")
		}
	case <-time.After(time.Second):
		t.Fatal("the caller of the cancelled payment never got an answer")
	}
}

func TestShutdown_CancelsQueuedCharges(t *testing.T) {
	checkNoLeak(t)
	// One slot. order-1 takes it and hangs; order-2 waits for the slot.
	gw := func(ctx context.Context, req Request) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}
	p := New(gw, Config{MaxInFlight: 1, Retry: RetryConfig{MaxAttempts: 1, AttemptTimeout: time.Hour}})

	errs := make(chan error, 2)
	for _, key := range []string{"order-1", "order-2"} {
		go func() {
			_, err := p.Pay(context.Background(), req(key))
			errs <- err
		}()
	}
	waitFor(t, time.Second, "both payments to be accepted", func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return len(p.payments) == 2
	})

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	runWithin(t, 2*time.Second, func() { p.Shutdown(ctx) })

	for range 2 {
		select {
		case err := <-errs:
			if err == nil {
				t.Fatal("a cancelled payment reported success")
			}
		case <-time.After(time.Second):
			t.Fatal("a payment waiting for a slot never got an answer after Shutdown cancelled it")
		}
	}
}

func TestShutdown_Twice(t *testing.T) {
	checkNoLeak(t)
	p := newTestProcessor(&fakeBank{}, 10)
	for i := range 2 {
		if err := p.Shutdown(context.Background()); err != nil {
			t.Fatalf("Shutdown #%d = %v, want nil", i+1, err)
		}
	}
}

func TestShutdown_RaceWithPay(t *testing.T) {
	checkNoLeak(t)
	for round := range 500 {
		b := &fakeBank{}
		p := newTestProcessor(b, 4)
		errs := make([]error, 11)

		together(11, func(i int) {
			if i == 10 {
				errs[i] = p.Shutdown(context.Background())
				return
			}
			_, errs[i] = p.Pay(context.Background(), req(fmt.Sprintf("order-%d", i)))
		})

		for i, err := range errs {
			if err != nil && !errors.Is(err, ErrClosed) {
				t.Fatalf("round %d: call %d err = %v, want nil or ErrClosed", round, i, err)
			}
		}
	}
}
