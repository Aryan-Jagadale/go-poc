package wallet_test

import (
	"errors"
	"sync"
	"testing"

	"drill5/wallet"
)

// recorder is a test Notifier that remembers every message.
type recorder struct {
	mu   sync.Mutex
	msgs []string
}

func (r *recorder) Notify(walletID, message string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.msgs = append(r.msgs, walletID+": "+message)
	return nil
}

func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.msgs)
}

// --- Wallet ---

func TestDepositWithdrawBalance(t *testing.T) {
	w := wallet.NewWallet("w1", "alice")
	if err := w.Deposit(1000); err != nil {
		t.Fatal(err)
	}
	if err := w.Withdraw(300); err != nil {
		t.Fatal(err)
	}
	if got := w.Balance(); got != 700 {
		t.Fatalf("Balance = %d, want 700", got)
	}
}

func TestWithdrawInsufficientFunds(t *testing.T) {
	w := wallet.NewWallet("w1", "alice")
	_ = w.Deposit(100)
	err := w.Withdraw(500)
	if !errors.Is(err, wallet.ErrInsufficientFunds) {
		t.Fatalf("err = %v, want ErrInsufficientFunds", err)
	}
	if w.Balance() != 100 {
		t.Fatalf("Balance = %d, want 100 (unchanged)", w.Balance())
	}
}

func TestInvalidAmount(t *testing.T) {
	w := wallet.NewWallet("w1", "alice")
	for _, amt := range []int64{0, -5} {
		if err := w.Deposit(amt); !errors.Is(err, wallet.ErrInvalidAmount) {
			t.Errorf("Deposit(%d): err = %v, want ErrInvalidAmount", amt, err)
		}
		if err := w.Withdraw(amt); !errors.Is(err, wallet.ErrInvalidAmount) {
			t.Errorf("Withdraw(%d): err = %v, want ErrInvalidAmount", amt, err)
		}
	}
}

func TestConcurrentDeposits(t *testing.T) {
	w := wallet.NewWallet("w1", "alice")
	var wg sync.WaitGroup
	for range 100 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = w.Deposit(10)
		}()
	}
	wg.Wait()
	if got := w.Balance(); got != 1000 {
		t.Fatalf("Balance = %d, want 1000 (lost updates?)", got)
	}
}

// --- Service ---

func seededService(t *testing.T) (*recorder, func(string) int64, func(from, to string, amt int64) error) {
	t.Helper()
	repo := wallet.NewMemoryRepo()
	a := wallet.NewWallet("a", "alice")
	b := wallet.NewWallet("b", "bob")
	_ = a.Deposit(1000)
	_ = repo.Save(a)
	_ = repo.Save(b)
	rec := &recorder{}
	svc := wallet.NewService(repo, rec)
	bal := func(id string) int64 {
		n, err := svc.Balance(id)
		if err != nil {
			t.Fatalf("Balance(%s): %v", id, err)
		}
		return n
	}
	return rec, bal, svc.Transfer
}

func TestTransfer(t *testing.T) {
	rec, bal, transfer := seededService(t)
	if err := transfer("a", "b", 300); err != nil {
		t.Fatal(err)
	}
	if bal("a") != 700 || bal("b") != 300 {
		t.Fatalf("balances a=%d b=%d, want 700 and 300", bal("a"), bal("b"))
	}
	if rec.count() != 2 {
		t.Fatalf("notifications = %d, want 2", rec.count())
	}
}

func TestTransferInsufficientFunds(t *testing.T) {
	rec, bal, transfer := seededService(t)
	if err := transfer("a", "b", 5000); !errors.Is(err, wallet.ErrInsufficientFunds) {
		t.Fatalf("err = %v, want ErrInsufficientFunds", err)
	}
	if bal("a") != 1000 || bal("b") != 0 || rec.count() != 0 {
		t.Fatal("a failed transfer must change nothing and notify nobody")
	}
}

func TestTransferUnknownWallet(t *testing.T) {
	_, _, transfer := seededService(t)
	if err := transfer("a", "ghost", 10); !errors.Is(err, wallet.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

// --- Part A target: uncomment AFTER your refactor ---
// A store with only the 2 methods Service actually uses. With today's
// 10-method Repository this cannot be passed to NewService.
type tinyStore struct {
	m map[string]*wallet.Wallet
}

func (s *tinyStore) Get(id string) (*wallet.Wallet, error) {
	w, ok := s.m[id]
	if !ok {
		return nil, wallet.ErrNotFound
	}
	return w, nil
}

func (s *tinyStore) Save(w *wallet.Wallet) error {
	s.m[w.ID()] = w
	return nil
}

func TestServiceWithTinyStore(t *testing.T) {
	a, b := wallet.NewWallet("a", "alice"), wallet.NewWallet("b", "bob")
	_ = a.Deposit(500)
	svc := wallet.NewService(&tinyStore{m: map[string]*wallet.Wallet{"a": a, "b": b}}, &recorder{})
	if err := svc.Transfer("a", "b", 200); err != nil {
		t.Fatal(err)
	}
	if a.Balance() != 300 || b.Balance() != 200 {
		t.Fatalf("a=%d b=%d, want 300 and 200", a.Balance(), b.Balance())
	}
}
