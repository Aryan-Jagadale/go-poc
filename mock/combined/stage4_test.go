package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// --------------- pipeline counts ---------------

func TestPipelineCounts(t *testing.T) {
	svc := NewService(Config{
		Workers: 2,
		Process: func(ctx context.Context, p Payment) error {
			if p.MerchantID == "fail" {
				return errNotImplemented
			}
			return nil
		},
	})
	svc.Start()

	payments := []Payment{
		{MerchantID: "ok", Amount: 1, IdempotencyKey: "pc-1"},
		{MerchantID: "ok", Amount: 2, IdempotencyKey: "pc-2"},
		{MerchantID: "fail", Amount: 3, IdempotencyKey: "pc-3"},
		{MerchantID: "ok", Amount: 4, IdempotencyKey: "pc-4"},
		{MerchantID: "fail", Amount: 5, IdempotencyKey: "pc-5"},
	}
	for _, p := range payments {
		if err := svc.enqueue(p); err != nil {
			t.Fatalf("enqueue %s: %v", p.IdempotencyKey, err)
		}
	}

	svc.Close()

	snap := svc.stats.snapshot()
	okStats := snap["ok"]
	failStats := snap["fail"]

	if okStats == nil || okStats.Successes != 3 {
		t.Errorf("ok successes: got %v, want 3", okStats)
	}
	if failStats == nil || failStats.Failures != 2 {
		t.Errorf("fail failures: got %v, want 2", failStats)
	}
}

func TestPipelineCountsConcurrent(t *testing.T) {
	const n = 200
	svc := NewService(Config{
		Workers:   8,
		QueueSize: n,
		Process: func(ctx context.Context, p Payment) error {
			return nil
		},
	})
	svc.Start()

	for i := 0; i < n; i++ {
		p := Payment{
			MerchantID:     "m",
			Amount:         1,
			IdempotencyKey: idempotencyKey(i),
		}
		if err := svc.enqueue(p); err != nil {
			t.Fatalf("enqueue %d: %v", i, err)
		}
	}

	svc.Close()

	snap := svc.stats.snapshot()
	if snap["m"] == nil || snap["m"].Successes != n {
		t.Errorf("got %v successes, want %d", snap["m"], n)
	}
}

func idempotencyKey(i int) string {
	return "key-" + string(rune('A'+i%26)) + string(rune('0'+i/26))
}

// --------------- GET /stats endpoint ---------------

func TestGetStats(t *testing.T) {
	svc := NewService(Config{
		Workers: 1,
		Process: func(ctx context.Context, p Payment) error { return nil },
	})
	svc.Start()

	if err := svc.enqueue(Payment{MerchantID: "acme", Amount: 100, IdempotencyKey: "gs-1"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.enqueue(Payment{MerchantID: "acme", Amount: 200, IdempotencyKey: "gs-2"}); err != nil {
		t.Fatal(err)
	}

	// Let workers process.
	time.Sleep(200 * time.Millisecond)

	srv := httptest.NewServer(svc.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/stats")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	var stats map[string]*MerchantStats
	if err := json.NewDecoder(resp.Body).Decode(&stats); err != nil {
		t.Fatal(err)
	}

	if stats["acme"] == nil || stats["acme"].Successes < 2 {
		t.Errorf("stats = %+v, want acme.Successes >= 2", stats["acme"])
	}

	svc.Close()
}

// --------------- drain + pipeline close ---------------

func TestCloseWaitsForPipeline(t *testing.T) {
	processed := make(chan struct{})
	svc := NewService(Config{
		Workers: 1,
		Process: func(ctx context.Context, p Payment) error {
			<-processed // block until test says go
			return nil
		},
	})
	svc.Start()

	if err := svc.enqueue(Payment{MerchantID: "x", Amount: 1, IdempotencyKey: "cwp-1"}); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		svc.Close()
		close(done)
	}()

	// Close should not return yet — the worker is blocked.
	select {
	case <-done:
		t.Fatal("Close returned before worker finished")
	case <-time.After(100 * time.Millisecond):
	}

	close(processed) // let the worker finish

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return after workers drained")
	}

	// After Close, the stats pipeline must have finished.
	snap := svc.stats.snapshot()
	if snap["x"] == nil || snap["x"].Successes != 1 {
		t.Errorf("stats = %+v, want x.Successes == 1", snap["x"])
	}
}

// --------------- deadline enforcement ---------------

func TestCloseRespectsDeadline(t *testing.T) {
	block := make(chan struct{})
	svc := NewService(Config{
		Workers:         1,
		ShutdownTimeout: 300 * time.Millisecond,
		Process: func(ctx context.Context, p Payment) error {
			<-block // never returns
			return nil
		},
	})
	svc.Start()

	if err := svc.enqueue(Payment{MerchantID: "hang", Amount: 1, IdempotencyKey: "dl-1"}); err != nil {
		t.Fatal(err)
	}

	// Give the worker a moment to pick up the payment and block.
	time.Sleep(50 * time.Millisecond)

	start := time.Now()
	svc.Close()
	elapsed := time.Since(start)

	// Close should return around ShutdownTimeout, not hang forever.
	if elapsed > 2*time.Second {
		t.Fatalf("Close took %v, want ≤ ~300ms", elapsed)
	}
	if elapsed < 200*time.Millisecond {
		t.Fatalf("Close returned in %v, expected it to wait ~300ms", elapsed)
	}

	close(block) // cleanup
}

// --------------- no goroutine leaks ---------------

func TestNoGoroutineLeak(t *testing.T) {
	before := runtime.NumGoroutine()

	svc := NewService(Config{
		Workers: 4,
		Process: func(ctx context.Context, p Payment) error { return nil },
	})
	svc.Start()

	for i := 0; i < 20; i++ {
		_ = svc.enqueue(Payment{
			MerchantID:     "m",
			Amount:         1,
			IdempotencyKey: idempotencyKey(1000 + i),
		})
	}

	svc.Close()

	// Give runtime a moment to clean up goroutines.
	time.Sleep(100 * time.Millisecond)

	after := runtime.NumGoroutine()
	leaked := after - before
	if leaked > 2 { // allow a small margin for test runtime goroutines
		t.Errorf("goroutine leak: %d before, %d after (%d leaked)", before, after, leaked)
	}
}

// --------------- 503 after shutdown ---------------

func TestEnqueueAfterClose(t *testing.T) {
	svc := NewService(Config{
		Workers: 1,
		Process: func(ctx context.Context, p Payment) error { return nil },
	})
	svc.Start()
	svc.Close()

	err := svc.enqueue(Payment{MerchantID: "late", Amount: 1, IdempotencyKey: "eac-1"})
	if err != errClosed {
		t.Errorf("enqueue after close: got %v, want errClosed", err)
	}
}

func TestHTTP503AfterClose(t *testing.T) {
	svc := NewService(Config{
		Workers: 1,
		Process: func(ctx context.Context, p Payment) error { return nil },
	})
	svc.Start()
	svc.Close()

	srv := httptest.NewServer(svc.Handler())
	defer srv.Close()

	body := `{"merchant_id":"late","amount":1,"idempotency_key":"h503-1"}`
	resp, err := http.Post(srv.URL+"/payments", "application/json",
		strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", resp.StatusCode)
	}
}

// --------------- double close safety ---------------

func TestDoubleClose(t *testing.T) {
	svc := NewService(Config{
		Workers: 1,
		Process: func(ctx context.Context, p Payment) error { return nil },
	})
	svc.Start()

	var wg sync.WaitGroup
	wg.Add(2)
	for i := 0; i < 2; i++ {
		go func() {
			defer wg.Done()
			svc.Close()
		}()
	}
	wg.Wait()
}
