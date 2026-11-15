package main

import (
	"errors"
	"fmt"
)

// --- Sentinel errors: callers check these with errors.Is ---

var (
	ErrAccountNotFound   = errors.New("account not found")
	ErrInsufficientFunds = errors.New("insufficient funds")
)

// --- Custom error types: callers extract these with errors.As ---

// ValidationError means the payment request itself is malformed.
type ValidationError struct {
	Field  string
	Reason string
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("invalid %s: %s", e.Field, e.Reason)
}

// TransferError wraps every failure from Ledger.Transfer with the payment ID,
// so ops can trace which payment failed.
type TransferError struct {
	PaymentID string
	Err       error
}

func (t *TransferError) Error() string {
	if t == nil {
		return "<nil>"
	}
	if t.Err == nil {
		return fmt.Sprintf("payment %s: unknown error", t.PaymentID)
	}
	return fmt.Sprintf("payment %s: %v", t.PaymentID, t.Err)
}

func (t *TransferError) Unwrap() error {
	if t == nil {
		return nil
	}
	return t.Err
}

type InsufficientFundsError struct {
	Balance, Amount int64
}

func (e *InsufficientFundsError) Error() string {
	return fmt.Sprintf("insufficient funds: balance=%d amount=%d", e.Balance, e.Amount)
}

func (e *InsufficientFundsError) Shortfall() int64 { return e.Amount - e.Balance }

// Tells errors.Is "I count as ErrInsufficientFunds", so old checks keep working.
func (e *InsufficientFundsError) Is(target error) bool { return target == ErrInsufficientFunds }

// --- Domain ---

type Payment struct {
	ID     string
	From   string
	To     string
	Amount int64 // paise
}

type Ledger struct {
	balances map[string]int64
}

func NewLedger(balances map[string]int64) *Ledger {
	return &Ledger{balances: balances}
}

func (l *Ledger) Balance(account string) (int64, bool) {
	b, ok := l.balances[account]
	return b, ok
}

// Validate checks the payment request.
func Validate(p Payment) error {
	if p.Amount <= 0 {
		return &ValidationError{Field: "Amount", Reason: "must be positive"}
	}
	if p.From == p.To {
		return &ValidationError{Field: "To", Reason: "cannot equal From"}
	}
	return nil
}

// Transfer validates p and moves Amount from p.From to p.To.
func (l *Ledger) Transfer(p Payment) error {
	if err := Validate(p); err != nil {
		return &TransferError{PaymentID: p.ID, Err: err}
	}

	fromBalance, ok := l.balances[p.From]
	if !ok {
		return &TransferError{
			PaymentID: p.ID,
			Err:       fmt.Errorf("%w: %s", ErrAccountNotFound, p.From),
		}
	}

	toBalance, ok := l.balances[p.To]
	if !ok {
		return &TransferError{
			PaymentID: p.ID,
			Err:       fmt.Errorf("%w: %s", ErrAccountNotFound, p.To),
		}
	}

	if fromBalance < p.Amount {
		return &TransferError{
			PaymentID: p.ID,
			Err: &InsufficientFundsError{
				Balance: fromBalance,
				Amount:  p.Amount,
			},
		}
	}

	l.balances[p.From] = fromBalance - p.Amount
	l.balances[p.To] = toBalance + p.Amount
	return nil
}

func main() {
	valid := Payment{ID: "p1", From: "alice", To: "bob", Amount: 500}
	err := Validate(valid)
	fmt.Printf("Validate(valid) == nil? %v   (dynamic type in the box: %T)\n", err == nil, err)
}
