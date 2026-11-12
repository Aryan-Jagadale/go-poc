package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"golang.org/x/sync/errgroup"
)

// Checker is one external check on a payment (fraud, KYC). It must respect ctx.
type Checker func(ctx context.Context, p Payment) error

// checkTimeout bounds fraud + KYC together.
const checkTimeout = 2 * time.Second

var (
	errMerchantDisabled = errors.New("merchant disabled")
	errAmountTooHigh    = errors.New("amount above merchant limit")
)

// runChecks runs fraud and kyc AT THE SAME TIME.
//
// TODO(you):
//   - both checks together get at most checkTimeout, on top of whatever
//     deadline the parent ctx already has
//   - the first check to fail cancels the other one's ctx
//   - return the FIRST real error (e.g. errFraudRejected), not the
//     "context canceled" the other check returns after being cancelled
//   - when runChecks returns, neither check may still be running
//   - golang.org/x/sync/errgroup is already in go.mod
func runChecks(ctx context.Context, p Payment, fraud, kyc Checker) error {
	actx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	errs, gctx := errgroup.WithContext(actx)

	errs.Go(func() error {
		return fraud(gctx, p)
	})

	errs.Go(func() error {
		return kyc(gctx, p)
	})

	return errs.Wait()
}

// processPayment is the default cfg.Process (Stage 2+).
//
// Stage 3 wiring (given). Your Stage 2 logic is preserved inside the idem.Do func.
// The new parts call the three functions YOU write: chargeWithRetry, Ledger.Transfer,
// and the whole thing is wrapped in idem.Do so duplicates never double-charge.
func (s *Service) processPayment(ctx context.Context, p Payment) error {
	result := s.idem.Do(p.IdempotencyKey, func() Result {
		// 1. config (same as your Stage 2 code)
		mc, err := s.configs.Get(ctx, p.MerchantID)
		if err != nil {
			return Result{Status: "error", Err: fmt.Errorf("config: %w", err)}
		}
		if !mc.Enabled {
			return Result{Status: "declined", Err: fmt.Errorf("merchant %s: %w", p.MerchantID, errMerchantDisabled)}
		}
		if p.Amount > mc.MaxAmount {
			return Result{Status: "declined", Err: fmt.Errorf("amount %d over limit %d: %w", p.Amount, mc.MaxAmount, errAmountTooHigh)}
		}

		// 2. fraud + KYC (same as Stage 2)
		if err := runChecks(ctx, p, s.cfg.Fraud, s.cfg.KYC); err != nil {
			return Result{Status: "declined", Err: err}
		}

		// 3. charge bank with retry (Stage 3 — calls YOUR chargeWithRetry)
		if err := chargeWithRetry(ctx, p, s.cfg.Charge, s.cfg.MaxRetries); err != nil {
			s.dlq.Push(p)
			return Result{Status: "failed", Err: err}
		}

		// 4. ledger transfer (Stage 3 — calls YOUR Ledger.Transfer)
		if err := s.ledger.Transfer("customer", p.MerchantID, p.Amount); err != nil {
			return Result{Status: "error", Err: fmt.Errorf("ledger: %w", err)}
		}

		return Result{Status: "success"}
	})
	return result.Err
}
