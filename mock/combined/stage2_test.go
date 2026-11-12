package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ---------- helpers ----------

// sleepCheck succeeds after d unless ctx ends first.
func sleepCheck(d time.Duration) Checker {
	return func(ctx context.Context, p Payment) error {
		select {
		case <-time.After(d):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// failAfter returns err after d unless ctx ends first.
func failAfter(d time.Duration, err error) Checker {
	return func(ctx context.Context, p Payment) error {
		select {
		case <-time.After(d):
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// waitsForCancel blocks until ctx is done (or 5s), recording that it saw the cancel.
func waitsForCancel(sawCancel, finished *atomic.Bool) Checker {
	return func(ctx context.Context, p Payment) error {
		defer finished.Store(true)
		select {
		case <-ctx.Done():
			sawCancel.Store(true)
			return ctx.Err()
		case <-time.After(5 * time.Second):
			return nil
		}
	}
}

var testPayment = Payment{MerchantID: "m1", Amount: 100, IdempotencyKey: "k1"}

// ---------- runChecks ----------

func TestStage2_ChecksRunConcurrently(t *testing.T) {
	start := time.Now()
	err := runChecks(context.Background(), testPayment, sleepCheck(300*time.Millisecond), sleepCheck(300*time.Millisecond))
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("both checks pass: want nil, got %v", err)
	}
	if elapsed > 550*time.Millisecond {
		t.Fatalf("two 300ms checks took %v: they are running one after the other", elapsed)
	}
}

func TestStage2_ChecksGetTimeoutDeadline(t *testing.T) {
	check := func(ctx context.Context, p Payment) error {
		dl, ok := ctx.Deadline()
		if !ok {
			t.Errorf("check ctx has no deadline: the 2s timeout is missing")
			return nil
		}
		if left := time.Until(dl); left > checkTimeout+50*time.Millisecond {
			t.Errorf("check ctx deadline is %v away, want at most %v", left, checkTimeout)
		}
		return nil
	}
	if err := runChecks(context.Background(), testPayment, check, check); err != nil {
		t.Fatalf("want nil, got %v", err)
	}
}

func TestStage2_FraudFailureCancelsKYC(t *testing.T) {
	var sawCancel, finished atomic.Bool
	start := time.Now()
	err := runChecks(context.Background(), testPayment,
		failAfter(50*time.Millisecond, errFraudRejected),
		waitsForCancel(&sawCancel, &finished))
	elapsed := time.Since(start)

	if !errors.Is(err, errFraudRejected) {
		t.Fatalf("want errFraudRejected (the FIRST failure), got %v", err)
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("fraud failed at 50ms but runChecks took %v: KYC was not cancelled", elapsed)
	}
	if !sawCancel.Load() {
		t.Fatal("KYC never saw its ctx cancelled")
	}
	if !finished.Load() {
		t.Fatal("runChecks returned while KYC was still running")
	}
}

func TestStage2_KYCFailureCancelsFraud(t *testing.T) {
	var sawCancel, finished atomic.Bool
	err := runChecks(context.Background(), testPayment,
		waitsForCancel(&sawCancel, &finished),
		failAfter(50*time.Millisecond, errKYCFailed))
	if !errors.Is(err, errKYCFailed) {
		t.Fatalf("want errKYCFailed, got %v", err)
	}
	if !sawCancel.Load() || !finished.Load() {
		t.Fatalf("fraud should be cancelled and finished: sawCancel=%v finished=%v",
			sawCancel.Load(), finished.Load())
	}
}

func TestStage2_ChecksTimeOutAt2s(t *testing.T) {
	var s1, f1, s2, f2 atomic.Bool
	start := time.Now()
	err := runChecks(context.Background(), testPayment, waitsForCancel(&s1, &f1), waitsForCancel(&s2, &f2))
	elapsed := time.Since(start)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want context.DeadlineExceeded, got %v", err)
	}
	if elapsed < checkTimeout-100*time.Millisecond || elapsed > checkTimeout+600*time.Millisecond {
		t.Fatalf("want about %v, took %v", checkTimeout, elapsed)
	}
}

func TestStage2_ChecksRespectParentCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	defer cancel()

	var s1, f1, s2, f2 atomic.Bool
	start := time.Now()
	err := runChecks(ctx, testPayment, waitsForCancel(&s1, &f1), waitsForCancel(&s2, &f2))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("parent cancelled: want context.Canceled, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("parent cancelled at 100ms but runChecks took %v", elapsed)
	}
}

// ---------- flightGroup ----------

func TestStage2_FlightGroupDedupes(t *testing.T) {
	g := flightGroup{calls: make(map[string]*call)}
	var runs atomic.Int64
	release := make(chan struct{})
	fn := func() (MerchantConfig, error) {
		runs.Add(1)
		<-release
		return MerchantConfig{MerchantID: "m1", MaxAmount: 42}, nil
	}

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := g.Do("m1", fn)
			if err != nil || v.MaxAmount != 42 {
				t.Errorf("waiter got (%+v, %v), want the shared result", v, err)
			}
		}()
	}
	time.Sleep(100 * time.Millisecond) // let all 50 pile up on the in-flight call
	close(release)
	wg.Wait()

	if n := runs.Load(); n != 1 {
		t.Fatalf("50 concurrent Do calls for one key: fn ran %d times, want 1", n)
	}
}

func TestStage2_FlightGroupSharesErrorAndForgets(t *testing.T) {
	g := flightGroup{calls: make(map[string]*call)}
	boom := errors.New("boom")
	var runs atomic.Int64

	release := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := g.Do("k", func() (MerchantConfig, error) {
				runs.Add(1)
				<-release
				return MerchantConfig{}, boom
			})
			if !errors.Is(err, boom) {
				t.Errorf("every waiter must get the shared error, got %v", err)
			}
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if runs.Load() != 1 {
		t.Fatalf("fn ran %d times, want 1", runs.Load())
	}

	// Once finished, the key is forgotten: the next Do runs fn again.
	v, err := g.Do("k", func() (MerchantConfig, error) {
		runs.Add(1)
		return MerchantConfig{MaxAmount: 7}, nil
	})
	if err != nil || v.MaxAmount != 7 || runs.Load() != 2 {
		t.Fatalf("after completion Do must run fn again: got (%+v, %v), runs=%d", v, err, runs.Load())
	}
}

// ---------- configCache ----------

func countingLoader(loads *atomic.Int64, delay time.Duration) ConfigLoader {
	return func(ctx context.Context, id string) (MerchantConfig, error) {
		loads.Add(1)
		time.Sleep(delay)
		return MerchantConfig{MerchantID: id, Enabled: true, MaxAmount: 1000}, nil
	}
}

func TestStage2_Cache100ConcurrentMissesOneLoad(t *testing.T) {
	var loads atomic.Int64
	c := newConfigCache(countingLoader(&loads, 100*time.Millisecond), time.Minute)

	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			cfg, err := c.Get(context.Background(), "m1")
			if err != nil || cfg.MerchantID != "m1" || cfg.MaxAmount != 1000 {
				t.Errorf("Get = (%+v, %v)", cfg, err)
			}
		}()
	}
	close(start)
	wg.Wait()

	if n := loads.Load(); n != 1 {
		t.Fatalf("100 concurrent Gets for an uncached merchant: %d loads, want exactly 1", n)
	}
}

func TestStage2_CachePerMerchant(t *testing.T) {
	var loads atomic.Int64
	c := newConfigCache(countingLoader(&loads, 50*time.Millisecond), time.Minute)

	var wg sync.WaitGroup
	for m := 0; m < 10; m++ {
		for i := 0; i < 10; i++ {
			wg.Add(1)
			go func(id string) {
				defer wg.Done()
				cfg, err := c.Get(context.Background(), id)
				if err != nil || cfg.MerchantID != id {
					t.Errorf("Get(%s) = (%+v, %v)", id, cfg, err)
				}
			}(fmt.Sprintf("m%d", m))
		}
	}
	wg.Wait()
	if n := loads.Load(); n != 10 {
		t.Fatalf("10 merchants: %d loads, want 10", n)
	}
}

func TestStage2_CacheHitWithinTTL(t *testing.T) {
	var loads atomic.Int64
	c := newConfigCache(countingLoader(&loads, 0), time.Minute)
	for i := 0; i < 5; i++ {
		if _, err := c.Get(context.Background(), "m1"); err != nil {
			t.Fatal(err)
		}
	}
	if n := loads.Load(); n != 1 {
		t.Fatalf("5 sequential Gets within TTL: %d loads, want 1", n)
	}
}

func TestStage2_CacheExpiresAfterTTL(t *testing.T) {
	var loads atomic.Int64
	c := newConfigCache(countingLoader(&loads, 0), 50*time.Millisecond)
	if _, err := c.Get(context.Background(), "m1"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if _, err := c.Get(context.Background(), "m1"); err != nil {
		t.Fatal(err)
	}
	if n := loads.Load(); n != 2 {
		t.Fatalf("Get after TTL expired must reload: %d loads, want 2", n)
	}
}

func TestStage2_CacheDoesNotCacheErrors(t *testing.T) {
	var loads atomic.Int64
	down := errors.New("config service down")
	c := newConfigCache(func(ctx context.Context, id string) (MerchantConfig, error) {
		if loads.Add(1) == 1 {
			return MerchantConfig{}, down
		}
		return MerchantConfig{MerchantID: id, Enabled: true, MaxAmount: 5}, nil
	}, time.Minute)

	if _, err := c.Get(context.Background(), "m1"); !errors.Is(err, down) {
		t.Fatalf("first Get: want the loader error, got %v", err)
	}
	cfg, err := c.Get(context.Background(), "m1")
	if err != nil || cfg.MaxAmount != 5 {
		t.Fatalf("second Get must retry the load, got (%+v, %v)", cfg, err)
	}
}

// ---------- processPayment ----------

func stage2Service(loads *atomic.Int64) *Service {
	return NewService(Config{
		Fraud: func(ctx context.Context, p Payment) error {
			if p.Amount == 13 {
				return errFraudRejected
			}
			return nil
		},
		KYC: func(ctx context.Context, p Payment) error { return nil },
		LoadConfig: func(ctx context.Context, id string) (MerchantConfig, error) {
			loads.Add(1)
			time.Sleep(50 * time.Millisecond)
			return MerchantConfig{MerchantID: id, Enabled: id != "off", MaxAmount: 500}, nil
		},
	})
}

func TestStage2_ProcessPaymentRules(t *testing.T) {
	var loads atomic.Int64
	s := stage2Service(&loads)
	ctx := context.Background()

	cases := []struct {
		name string
		p    Payment
		want error
	}{
		{"ok", Payment{"m1", 100, "k1"}, nil},
		{"disabled merchant", Payment{"off", 100, "k2"}, errMerchantDisabled},
		{"over merchant limit", Payment{"m1", 501, "k3"}, errAmountTooHigh},
		{"fraud rejects", Payment{"m1", 13, "k4"}, errFraudRejected},
	}
	for _, tc := range cases {
		err := s.processPayment(ctx, tc.p)
		if tc.want == nil && err != nil {
			t.Errorf("%s: want nil, got %v", tc.name, err)
		}
		if tc.want != nil && !errors.Is(err, tc.want) {
			t.Errorf("%s: want %v, got %v", tc.name, tc.want, err)
		}
	}
}

func TestStage2_ProcessPaymentSharesConfigLoad(t *testing.T) {
	var loads atomic.Int64
	s := stage2Service(&loads)

	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := s.processPayment(context.Background(), Payment{"m1", 10, fmt.Sprintf("k%d", i)}); err != nil {
				t.Errorf("want nil, got %v", err)
			}
		}(i)
	}
	wg.Wait()
	if n := loads.Load(); n != 1 {
		t.Fatalf("100 concurrent payments for one merchant: %d config loads, want 1", n)
	}
}

func TestStage2_WorkersUseProcessPaymentByDefault(t *testing.T) {
	var loads, checks atomic.Int64
	svc := NewService(Config{
		Fraud: func(ctx context.Context, p Payment) error { checks.Add(1); return nil },
		KYC:   func(ctx context.Context, p Payment) error { checks.Add(1); return nil },
		LoadConfig: func(ctx context.Context, id string) (MerchantConfig, error) {
			loads.Add(1)
			return MerchantConfig{MerchantID: id, Enabled: true, MaxAmount: 1000}, nil
		},
	})
	svc.Start()
	defer svc.Close()

	if code := post(svc.Handler(), paymentJSON("w1", 10, "k1")); code != http.StatusAccepted {
		t.Fatalf("want 202, got %d", code)
	}
	waitFor(t, 2*time.Second, func() bool { return checks.Load() == 2 },
		"worker never ran fraud + KYC: is processPayment the default Process?")
	if loads.Load() != 1 {
		t.Fatalf("want 1 config load, got %d", loads.Load())
	}
}
