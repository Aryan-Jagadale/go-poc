// Package wallet was written by an enthusiastic teammate who put an interface
// on everything. It WORKS and all current tests pass.
//
// Your job: simplify it. Remove every interface that isn't earning its keep,
// keep the ones that are, and be ready to justify each decision.
//
// Constraints:
//   - The tests in wallet_test.go must stay green (they only use the
//     exported API through constructors and methods).
//   - After the refactor, the concrete wallet type must be named Wallet,
//     so the Part A target test can use *wallet.Wallet.
package wallet

import (
	"errors"
	"fmt"
	"sync"
)

var (
	ErrInvalidAmount     = errors.New("wallet: amount must be positive")
	ErrInsufficientFunds = errors.New("wallet: insufficient funds")
	ErrNotFound          = errors.New("wallet: not found")
)

// ---------------------------------------------------------------- Money

type Money struct {
	amount   int64
	currency string
}

func NewMoney(amount int64, currency string) Money {
	return Money{amount: amount, currency: currency}
}

func (m Money) Amount() int64     { return m.amount }
func (m Money) Currency() string  { return m.currency }
func (m Money) Add(o Money) Money { return Money{m.amount + o.Amount(), m.currency} }
func (m Money) Sub(o Money) Money { return Money{m.amount - o.Amount(), m.currency} }

// ------------------------------------------------------------ Validator

func validate(amount int64) error {
	if amount <= 0 {
		return ErrInvalidAmount
	}
	return nil
}

// --------------------------------------------------------------- Wallet

type Wallet struct {
	mu      sync.Mutex
	id      string
	owner   string
	balance Money
}

func NewWallet(id, owner string) *Wallet {
	return &Wallet{id: id, owner: owner, balance: NewMoney(0, "INR")}
}

func (w *Wallet) ID() string    { return w.id }
func (w *Wallet) Owner() string { return w.owner }

func (w *Wallet) Deposit(amount int64) error {
	if err := validate(amount); err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.balance = w.balance.Add(NewMoney(amount, "INR"))
	return nil
}

func (w *Wallet) Withdraw(amount int64) error {
	if err := validate(amount); err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.balance.Amount() < amount {
		return fmt.Errorf("wallet %s: balance %d < %d: %w", w.id, w.balance.Amount(), amount, ErrInsufficientFunds)
	}
	w.balance = w.balance.Sub(NewMoney(amount, "INR"))
	return nil
}

func (w *Wallet) Balance() int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.balance.Amount()
}

// ----------------------------------------------------------- Repository

type Repository interface {
	Get(id string) (*Wallet, error)
	Save(w *Wallet) error
}

type MemoryRepo struct {
	mu   sync.Mutex
	data map[string]*Wallet
}

func NewMemoryRepo() *MemoryRepo {
	return &MemoryRepo{data: make(map[string]*Wallet)}
}

func (r *MemoryRepo) Get(id string) (*Wallet, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	w, ok := r.data[id]
	if !ok {
		return nil, fmt.Errorf("wallet %s: %w", id, ErrNotFound)
	}
	return w, nil
}

func (r *MemoryRepo) Save(w *Wallet) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.data[w.ID()] = w
	return nil
}

func (r *MemoryRepo) Delete(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.data, id)
	return nil
}

func (r *MemoryRepo) List() ([]*Wallet, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*Wallet, 0, len(r.data))
	for _, w := range r.data {
		out = append(out, w)
	}
	return out, nil
}

func (r *MemoryRepo) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.data)
}

func (r *MemoryRepo) Exists(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.data[id]
	return ok
}

func (r *MemoryRepo) Update(id string, fn func(*Wallet) error) error {
	w, err := r.Get(id)
	if err != nil {
		return err
	}
	return fn(w)
}

func (r *MemoryRepo) FindByOwner(owner string) ([]*Wallet, error) {
	all, _ := r.List()
	var out []*Wallet
	for _, w := range all {
		if w.Owner() == owner {
			out = append(out, w)
		}
	}
	return out, nil
}

func (r *MemoryRepo) Ping() error  { return nil }
func (r *MemoryRepo) Close() error { return nil }

// ------------------------------------------------------------- Notifier

type Notifier interface {
	Notify(walletID, message string) error
}

// EmailNotifier would send an email in production.
type EmailNotifier struct {
	From string
	mu   sync.Mutex
	sent []string
}

func (e *EmailNotifier) Notify(walletID, message string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.sent = append(e.sent, walletID+": "+message)
	return nil
}

// SMSNotifier would send a text message in production.
type SMSNotifier struct {
	Provider string
	mu       sync.Mutex
	sent     []string
}

func (s *SMSNotifier) Notify(walletID, message string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, walletID+": "+message)
	return nil
}

// -------------------------------------------------------------- Service

type Service struct {
	repo     Repository
	notifier Notifier
}

func NewService(repo Repository, notifier Notifier) *Service {
	return &Service{repo: repo, notifier: notifier}
}

func (s *Service) Transfer(from, to string, amount int64) error {
	if err := validate(amount); err != nil {
		return err
	}
	src, err := s.repo.Get(from)
	if err != nil {
		return err
	}
	dst, err := s.repo.Get(to)
	if err != nil {
		return err
	}
	if err := src.Withdraw(amount); err != nil {
		return err
	}
	if err := dst.Deposit(amount); err != nil {
		return err
	}
	if err := s.repo.Save(src); err != nil {
		return err
	}
	if err := s.repo.Save(dst); err != nil {
		return err
	}
	_ = s.notifier.Notify(src.ID(), fmt.Sprintf("sent %d to %s", amount, dst.ID()))
	_ = s.notifier.Notify(dst.ID(), fmt.Sprintf("received %d from %s", amount, src.ID()))
	return nil
}

func (s *Service) Balance(id string) (int64, error) {
	w, err := s.repo.Get(id)
	if err != nil {
		return 0, err
	}
	return w.Balance(), nil
}
