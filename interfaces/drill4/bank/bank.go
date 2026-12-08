// Package bank is the bank team's SDK. Treat it as a third-party package:
// you may read it, but do NOT edit it.
package bank

import (
	"context"
	"errors"
	"net/http"
	"time"
)

var (
	// ErrDeclined is permanent: retrying will not help.
	ErrDeclined = errors.New("bank: card declined")
	// ErrUnavailable is transient: the same request may succeed on retry.
	ErrUnavailable = errors.New("bank: service unavailable")
)

type ChargeRequest struct {
	// IdempotencyKey lets the bank recognise a retried request
	// and not charge twice.
	IdempotencyKey string
	AccountID      string
	Amount         int64 // paise
}

type Receipt struct {
	TxnID  string
	Amount int64
}

type Mandate struct {
	ID        string
	AccountID string
	Limit     int64
}

// Client talks to the real bank over the network.
// In this sandbox there is no network, so every call fails.
type Client struct {
	baseURL string
	http    *http.Client
}

func NewClient(baseURL string) *Client {
	return &Client{baseURL: baseURL, http: &http.Client{Timeout: 10 * time.Second}}
}

func (c *Client) Charge(ctx context.Context, req ChargeRequest) (Receipt, error) {
	return Receipt{}, ErrUnavailable
}

func (c *Client) Refund(ctx context.Context, txnID string) error {
	return ErrUnavailable
}

func (c *Client) GetBalance(ctx context.Context, accountID string) (int64, error) {
	return 0, ErrUnavailable
}

func (c *Client) ListTransactions(ctx context.Context, accountID string, limit int) ([]Receipt, error) {
	return nil, ErrUnavailable
}

func (c *Client) CreateMandate(ctx context.Context, accountID string, limit int64) (Mandate, error) {
	return Mandate{}, ErrUnavailable
}

func (c *Client) Ping(ctx context.Context) error {
	return ErrUnavailable
}
