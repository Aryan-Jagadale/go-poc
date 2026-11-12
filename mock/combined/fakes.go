package main

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"
)

// Fake external calls used when Config leaves them nil (e.g. in main).
// Tests inject their own. All of them respect ctx.

var (
	errFraudRejected = errors.New("fraud check rejected")
	errKYCFailed     = errors.New("kyc check failed")
)

func fakeDelay(ctx context.Context, min, max time.Duration) error {
	d := min + time.Duration(rand.Int64N(int64(max-min)))
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func fakeFraudCheck(ctx context.Context, p Payment) error {
	if err := fakeDelay(ctx, 100*time.Millisecond, 3*time.Second); err != nil {
		return err
	}
	if rand.IntN(10) == 0 {
		return errFraudRejected
	}
	return nil
}

func fakeKYCCheck(ctx context.Context, p Payment) error {
	if err := fakeDelay(ctx, 100*time.Millisecond, 3*time.Second); err != nil {
		return err
	}
	if rand.IntN(10) == 0 {
		return errKYCFailed
	}
	return nil
}

func fakeLoadConfig(ctx context.Context, merchantID string) (MerchantConfig, error) {
	if err := fakeDelay(ctx, 150*time.Millisecond, 250*time.Millisecond); err != nil {
		return MerchantConfig{}, err
	}
	return MerchantConfig{MerchantID: merchantID, Enabled: true, MaxAmount: 1_000_000}, nil
}

func fakeCharge(ctx context.Context, p Payment) error {
	return nil // always succeeds; tests inject failures
}
