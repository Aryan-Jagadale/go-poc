package main

import (
	"errors"
	"strings"
	"testing"
)

// --- Compile-time checks ---
var _ error = (*ValidationError)(nil)
var _ error = (*TransferError)(nil)

func newTestLedger() *Ledger {
	return NewLedger(map[string]int64{"alice": 1000, "bob": 200})
}

func assertBalances(t *testing.T, l *Ledger, alice, bob int64) {
	t.Helper()
	if b, _ := l.Balance("alice"); b != alice {
		t.Errorf("alice balance = %d, want %d", b, alice)
	}
	if b, _ := l.Balance("bob"); b != bob {
		t.Errorf("bob balance = %d, want %d", b, bob)
	}
}

// --- Part 1: the nil-interface bug ---

func TestValidateValidPaymentReturnsNil(t *testing.T) {
	err := Validate(Payment{ID: "p1", From: "alice", To: "bob", Amount: 500})
	if err != nil {
		t.Fatalf("valid payment: err != nil (dynamic type %T, value %v)", err, err)
	}
}

func TestValidateInvalidAmount(t *testing.T) {
	err := Validate(Payment{ID: "p1", From: "alice", To: "bob", Amount: 0})
	var verr *ValidationError
	if !errors.As(err, &verr) {
		t.Fatalf("expected *ValidationError, got %T: %v", err, err)
	}
	if verr.Field != "Amount" {
		t.Errorf("Field = %q, want Amount", verr.Field)
	}
}

func TestValidateSameAccount(t *testing.T) {
	err := Validate(Payment{ID: "p1", From: "alice", To: "alice", Amount: 10})
	var verr *ValidationError
	if !errors.As(err, &verr) {
		t.Fatalf("expected *ValidationError, got %T: %v", err, err)
	}
	if verr.Field != "To" {
		t.Errorf("Field = %q, want To", verr.Field)
	}
}

// --- Part 2: TransferError wrapping ---

func TestTransferErrorUnwrap(t *testing.T) {
	te := &TransferError{PaymentID: "x9", Err: ErrInsufficientFunds}
	if errors.Unwrap(te) != ErrInsufficientFunds {
		t.Error("errors.Unwrap(*TransferError) should return the inner error")
	}
	if !errors.Is(te, ErrInsufficientFunds) {
		t.Error("errors.Is should see through *TransferError")
	}
	if !strings.Contains(te.Error(), "x9") {
		t.Errorf("Error() = %q, should contain the payment ID", te.Error())
	}
}

// --- Part 3: Transfer ---

func TestTransferSuccess(t *testing.T) {
	l := newTestLedger()
	err := l.Transfer(Payment{ID: "p1", From: "alice", To: "bob", Amount: 300})
	if err != nil {
		t.Fatalf("unexpected error (dynamic type %T): %v", err, err)
	}
	assertBalances(t, l, 700, 500)
}

func TestTransferValidationFailure(t *testing.T) {
	l := newTestLedger()
	err := l.Transfer(Payment{ID: "p2", From: "alice", To: "bob", Amount: -5})

	var te *TransferError
	if !errors.As(err, &te) {
		t.Fatalf("expected *TransferError, got %T: %v", err, err)
	}
	if te.PaymentID != "p2" {
		t.Errorf("PaymentID = %q, want p2", te.PaymentID)
	}
	var verr *ValidationError
	if !errors.As(err, &verr) {
		t.Fatalf("errors.As should find *ValidationError inside the chain: %v", err)
	}
	assertBalances(t, l, 1000, 200)
}

func TestTransferUnknownAccount(t *testing.T) {
	l := newTestLedger()
	err := l.Transfer(Payment{ID: "p3", From: "alice", To: "ghost", Amount: 10})

	if !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("expected errors.Is(err, ErrAccountNotFound), got %v", err)
	}
	if !strings.Contains(err.Error(), "ghost") {
		t.Errorf("error %q should name the missing account", err.Error())
	}
	var te *TransferError
	if !errors.As(err, &te) || te.PaymentID != "p3" {
		t.Errorf("expected *TransferError with PaymentID p3, got %v", err)
	}
	assertBalances(t, l, 1000, 200)
}

func TestTransferUnknownSender(t *testing.T) {
	l := newTestLedger()
	err := l.Transfer(Payment{ID: "p4", From: "ghost", To: "bob", Amount: 10})
	if !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("expected errors.Is(err, ErrAccountNotFound), got %v", err)
	}
	assertBalances(t, l, 1000, 200)
}

func TestTransferInsufficientFunds(t *testing.T) {
	l := newTestLedger()
	err := l.Transfer(Payment{ID: "p5", From: "bob", To: "alice", Amount: 999})

	if !errors.Is(err, ErrInsufficientFunds) {
		t.Fatalf("expected errors.Is(err, ErrInsufficientFunds), got %v", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "200") || !strings.Contains(msg, "999") {
		t.Errorf("error %q should show balance (200) and amount (999)", msg)
	}
	var te *TransferError
	if !errors.As(err, &te) || te.PaymentID != "p5" {
		t.Errorf("expected *TransferError with PaymentID p5, got %v", err)
	}
	assertBalances(t, l, 1000, 200)
}
