package main

import (
	"errors"
	"sync"
)

var errInsufficientFunds = errors.New("insufficient funds")

type account struct {
	mu      sync.Mutex
	balance int64
}

// Ledger is an in-memory set of named accounts.
type Ledger struct {
	mu       sync.Mutex          // guards the accounts map
	accounts map[string]*account // each account has its own mu
}

func NewLedger() *Ledger {
	return &Ledger{accounts: make(map[string]*account)}
}

// getOrCreate returns the account for id, creating it if needed.
// Safe for concurrent use.
func (l *Ledger) getOrCreate(id string) *account {
	l.mu.Lock()
	defer l.mu.Unlock()
	a, ok := l.accounts[id]
	if !ok {
		a = &account{}
		l.accounts[id] = a
	}
	return a
}

// Credit adds amount to an account (used to pre-fund "customer").
func (l *Ledger) Credit(id string, amount int64) {
	a := l.getOrCreate(id)
	a.mu.Lock()
	a.balance += amount
	a.mu.Unlock()
}

// Balance returns the current balance of an account.
func (l *Ledger) Balance(id string) int64 {
	a := l.getOrCreate(id)
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.balance
}

// Transfer moves amount from one account to another atomically.
//
// The deadlock scenario (Drill 4):
//
//	G1: Transfer("A", "B", 100)  locks A, then tries to lock B
//	G2: Transfer("B", "A",  50)  locks B, then tries to lock A
//	→ DEADLOCK: G1 holds A, waits for B; G2 holds B, waits for A.
//
// TODO(you):
//   - get both accounts (getOrCreate)
//   - lock BOTH accounts, but always in the SAME order regardless of
//     which is "from" and which is "to" — Drill 4's pattern
//   - check that "from" has enough balance; if not, return errInsufficientFunds
//   - debit from, credit to
//   - unlock both
//
// Hint: compare the account IDs as strings (from < to). Whichever is
// smaller, lock that one first.
func (l *Ledger) Transfer(from, to string, amount int64) error {
	

	fromAccount := l.getOrCreate(from)
	toAccount := l.getOrCreate(to)



	if from < to {
		fromAccount.mu.Lock()
		toAccount.mu.Lock()
	} else {
		toAccount.mu.Lock()
		fromAccount.mu.Lock()
	}
	defer fromAccount.mu.Unlock()
	defer toAccount.mu.Unlock()

	if fromAccount.balance < amount {
		return errInsufficientFunds
	}

	fromAccount.balance -= amount
	toAccount.balance += amount

	return nil


}
