package payments

import (
	"context"
	"drill4/bank"
	"fmt"
	"sync"
	"time"
)

// step is what the fake bank does on one call.
type step struct {
	err  error // returned error (nil = success)
	hang bool  // block until the call's ctx is done, then return ctx.Err()
}

// fakeBank is a scripted, in-memory bank for tests.
//
//   - Call N uses script[N]; once the script runs out, the LAST step repeats.
//     An empty script means "always succeed".
//   - delay: every call waits this long first (respecting ctx), to make
//     concurrent calls overlap.
//   - On success it returns Receipt{TxnID: "txn-<n>", Amount: req.Amount},
//     where n is the call number starting at 1.
//   - It must be safe to call from many goroutines at once (tests use -race).
type fakeBank struct {
	script []step
	delay  time.Duration

	mu    sync.Mutex
	calls int
	reqs  []bank.ChargeRequest
}

// Charge must match the method your interface requires.
// TODO: implement using the rules above.
func (f *fakeBank) Charge(ctx context.Context, req bank.ChargeRequest) (bank.Receipt, error) {
	f.mu.Lock()
	var calls = f.calls + 1
	f.calls = calls
	f.reqs = append(f.reqs, req)

	f.mu.Unlock()

	// Determine which step to use.
	var s step
	if calls <= len(f.script) {
		s = f.script[calls-1]
	} else if len(f.script) > 0 {
		s = f.script[len(f.script)-1]
	}

	if s.err != nil {
		return bank.Receipt{}, s.err
	}

	if s.hang {
		<-ctx.Done()
		return bank.Receipt{}, ctx.Err()
	}
	// Slow bank: every call waits first, unless the caller gives up.
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
			// waited long enough: fall through to the normal answer below
		case <-ctx.Done():
			return bank.Receipt{}, ctx.Err()
		}
	}

	recipt := bank.Receipt{
		TxnID:  fmt.Sprintf("txn-%d", calls),
		Amount: req.Amount,
	}

	return recipt, nil
}

// Calls reports how many times Charge was called.
// TODO: implement.
func (f *fakeBank) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// Requests returns a copy of every request Charge received, in order.
// TODO: implement.
func (f *fakeBank) Requests() []bank.ChargeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]bank.ChargeRequest(nil), f.reqs...)
}
