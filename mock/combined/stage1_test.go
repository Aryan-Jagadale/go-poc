package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ---------- helpers ----------

func paymentJSON(merchant string, amount int64, key string) string {
	return fmt.Sprintf(`{"merchant_id":%q,"amount":%d,"idempotency_key":%q}`, merchant, amount, key)
}

func post(h http.Handler, body string) int {
	req := httptest.NewRequest(http.MethodPost, "/payments", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

func waitFor(t *testing.T, d time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out after %v: %s", d, msg)
}

// ---------- stage 1 tests ----------

func TestStage1_Accepted202AndProcessed(t *testing.T) {
	var processed atomic.Int64
	svc := NewService(Config{
		Process: func(ctx context.Context, p Payment) error {
			if p.MerchantID != "m1" || p.Amount != 100 || p.IdempotencyKey != "k1" {
				t.Errorf("payment decoded wrong: %+v", p)
			}
			processed.Add(1)
			return nil
		},
	})
	svc.Start()
	defer svc.Close()

	if code := post(svc.Handler(), paymentJSON("m1", 100, "k1")); code != http.StatusAccepted {
		t.Fatalf("want 202, got %d", code)
	}
	waitFor(t, time.Second, func() bool { return processed.Load() == 1 }, "payment was never processed")
}

func TestStage1_BadRequests(t *testing.T) {
	svc := NewService(Config{Process: func(context.Context, Payment) error { return nil }})
	svc.Start()
	defer svc.Close()
	h := svc.Handler()

	cases := map[string]string{
		"invalid json":     `{"merchant_id":`,
		"missing merchant": paymentJSON("", 100, "k"),
		"zero amount":      paymentJSON("m1", 0, "k"),
		"negative amount":  paymentJSON("m1", -5, "k"),
		"missing key":      paymentJSON("m1", 100, ""),
	}
	for name, body := range cases {
		if code := post(h, body); code != http.StatusBadRequest {
			t.Errorf("%s: want 400, got %d", name, code)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/payments", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET /payments: want 405, got %d", rec.Code)
	}
}

func TestStage1_RateLimitPerMerchant(t *testing.T) {
	svc := NewService(Config{
		QueueSize: 100,
		RateLimit: 5,
		Process:   func(context.Context, Payment) error { return nil },
	})
	svc.Start()
	defer svc.Close()
	h := svc.Handler()

	for i := 0; i < 5; i++ {
		if code := post(h, paymentJSON("m1", 10, fmt.Sprintf("a%d", i))); code != http.StatusAccepted {
			t.Fatalf("request %d for m1: want 202, got %d", i, code)
		}
	}
	if code := post(h, paymentJSON("m1", 10, "a-over")); code != http.StatusTooManyRequests {
		t.Fatalf("6th request for m1 within 1s: want 429, got %d", code)
	}
	// another merchant has its own bucket
	if code := post(h, paymentJSON("m2", 10, "b0")); code != http.StatusAccepted {
		t.Fatalf("m2 must not be limited by m1: want 202, got %d", code)
	}
	// 5/sec refill => one token every 200ms
	time.Sleep(300 * time.Millisecond)
	if code := post(h, paymentJSON("m1", 10, "a-refill")); code != http.StatusAccepted {
		t.Fatalf("m1 after refill: want 202, got %d", code)
	}
}

func TestStage1_QueueFull429Immediately(t *testing.T) {
	started := make(chan struct{}, 10)
	release := make(chan struct{})
	svc := NewService(Config{
		Workers:   1,
		QueueSize: 2,
		Process: func(ctx context.Context, p Payment) error {
			started <- struct{}{}
			<-release
			return nil
		},
	})
	svc.Start()
	defer svc.Close()
	defer close(release) // runs before Close
	h := svc.Handler()

	if code := post(h, paymentJSON("q0", 1, "k0")); code != http.StatusAccepted {
		t.Fatalf("first: want 202, got %d", code)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("worker never picked up first payment")
	}
	for i := 1; i <= 2; i++ {
		if code := post(h, paymentJSON(fmt.Sprintf("q%d", i), 1, "k")); code != http.StatusAccepted {
			t.Fatalf("queued %d: want 202, got %d", i, code)
		}
	}

	begin := time.Now()
	code := post(h, paymentJSON("q3", 1, "k"))
	elapsed := time.Since(begin)
	if code != http.StatusTooManyRequests {
		t.Fatalf("queue full: want 429, got %d", code)
	}
	if elapsed > 100*time.Millisecond {
		t.Fatalf("queue-full response must not block, took %v", elapsed)
	}
}

func TestStage1_DefaultsFourWorkersQueueTwenty(t *testing.T) {
	var inflight, peak atomic.Int64
	release := make(chan struct{})
	svc := NewService(Config{
		Process: func(ctx context.Context, p Payment) error {
			n := inflight.Add(1)
			for {
				old := peak.Load()
				if n <= old || peak.CompareAndSwap(old, n) {
					break
				}
			}
			<-release
			inflight.Add(-1)
			return nil
		},
	})
	svc.Start()
	defer svc.Close()
	defer close(release)
	h := svc.Handler()

	for i := 0; i < 4; i++ {
		if code := post(h, paymentJSON(fmt.Sprintf("d%d", i), 1, "k")); code != http.StatusAccepted {
			t.Fatalf("want 202, got %d", code)
		}
	}
	waitFor(t, time.Second, func() bool { return inflight.Load() == 4 }, "expected 4 workers busy")

	accepted, rejected := 0, 0
	for i := 4; i < 30; i++ {
		switch code := post(h, paymentJSON(fmt.Sprintf("d%d", i), 1, "k")); code {
		case http.StatusAccepted:
			accepted++
		case http.StatusTooManyRequests:
			rejected++
		default:
			t.Fatalf("unexpected status %d", code)
		}
	}
	if accepted != 20 || rejected != 6 {
		t.Fatalf("default queue capacity 20: want 20 accepted / 6 rejected, got %d / %d", accepted, rejected)
	}
	time.Sleep(50 * time.Millisecond)
	if p := peak.Load(); p != 4 {
		t.Fatalf("default pool size 4: peak concurrency = %d", p)
	}
}

func TestStage1_PanicDoesNotKillWorker(t *testing.T) {
	var processed atomic.Int64
	svc := NewService(Config{
		Workers: 1,
		Process: func(ctx context.Context, p Payment) error {
			if p.Amount == 13 {
				panic("unlucky payment")
			}
			processed.Add(1)
			return nil
		},
	})
	svc.Start()
	defer svc.Close()
	h := svc.Handler()

	if code := post(h, paymentJSON("p0", 13, "boom")); code != http.StatusAccepted {
		t.Fatalf("want 202, got %d", code)
	}
	for i := 1; i <= 3; i++ {
		if code := post(h, paymentJSON(fmt.Sprintf("p%d", i), 10, "ok")); code != http.StatusAccepted {
			t.Fatalf("want 202, got %d", code)
		}
	}
	waitFor(t, 2*time.Second, func() bool { return processed.Load() == 3 },
		"single worker stopped processing after a panic")
}

func TestStage1_CloseDrainsQueue(t *testing.T) {
	var processed atomic.Int64
	svc := NewService(Config{
		Workers: 1,
		Process: func(ctx context.Context, p Payment) error {
			time.Sleep(20 * time.Millisecond)
			processed.Add(1)
			return nil
		},
	})
	svc.Start()
	h := svc.Handler()
	for i := 0; i < 10; i++ {
		if code := post(h, paymentJSON(fmt.Sprintf("c%d", i), 1, "k")); code != http.StatusAccepted {
			t.Fatalf("want 202, got %d", code)
		}
	}
	svc.Close()
	if n := processed.Load(); n != 10 {
		t.Fatalf("Close must drain queued payments: processed %d of 10", n)
	}
}

func TestStage1_ConcurrentRequestsRaceSafe(t *testing.T) {
	var processed atomic.Int64
	svc := NewService(Config{
		QueueSize: 1000,
		RateLimit: 5,
		Process: func(ctx context.Context, p Payment) error {
			processed.Add(1)
			return nil
		},
	})
	svc.Start()
	h := svc.Handler()

	var accepted atomic.Int64
	var wg sync.WaitGroup
	for m := 0; m < 10; m++ {
		for r := 0; r < 20; r++ {
			wg.Add(1)
			go func(m, r int) {
				defer wg.Done()
				code := post(h, paymentJSON(fmt.Sprintf("m%d", m), 1, fmt.Sprintf("k%d-%d", m, r)))
				if code == http.StatusAccepted {
					accepted.Add(1)
				} else if code != http.StatusTooManyRequests {
					t.Errorf("unexpected status %d", code)
				}
			}(m, r)
		}
	}
	wg.Wait()
	svc.Close()

	// 10 merchants x 5 tokens; allow one refill token each on a slow -race run
	if a := accepted.Load(); a < 50 || a > 60 {
		t.Fatalf("want ~50 accepted (5 per merchant), got %d", a)
	}
	if processed.Load() != accepted.Load() {
		t.Fatalf("every accepted payment must be processed: accepted %d, processed %d",
			accepted.Load(), processed.Load())
	}
}
