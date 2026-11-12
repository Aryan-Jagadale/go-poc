package main

import (
	"context"
	"fmt"
	"log"
	"time"
)

// enqueue puts p on the queue WITHOUT blocking.
//
// TODO(you):
//   - if the service is closed, return errClosed
//   - if the queue has room, put p on it and return nil
//   - if the queue is full, return errQueueFull straight away
//   - Close may run at the same time as enqueue: a send on a closed channel panics
func (s *Service) enqueue(p Payment) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return errClosed
	}

	select {
	case s.queue <- p:
		return nil
	default:
		return errQueueFull
	}
}

// Start launches the stats pipeline and cfg.Workers worker goroutines.
func (s *Service) Start() {
	go s.stats.run()
	s.wg.Add(s.cfg.Workers)
	for i := 0; i < s.cfg.Workers; i++ {
		go func(id int) {
			defer s.wg.Done()
			s.worker(id)
		}(i)
	}
}

// worker processes payments from the queue until the queue is closed and empty.
//
// TODO(you)
func (s *Service) worker(id int) {
	for p := range s.queue {
		err := s.processOne(p)
		if err != nil {
			log.Printf("worker %d: failed to process %s %d (%s): %v", id, p.MerchantID, p.Amount, p.IdempotencyKey, err)
		}
		s.stats.results <- PaymentOutcome{
			MerchantID: p.MerchantID,
			Success:    err == nil,
		}
	}
}

// processOne runs cfg.Process for a single payment. A panic inside Process
// must be turned into an error here so the worker keeps going.
//
// TODO(you): use context.Background() for ctx in Stage 1 (Stage 4 changes this).
func (s *Service) processOne(p Payment) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic processing %s: %v", p.IdempotencyKey, r)
		}
	}()

	return s.cfg.Process(context.Background(), p)
}

// Close stops intake, drains workers and the stats pipeline, and returns.
// It must respect cfg.ShutdownTimeout: if the drain takes longer, Close
// returns anyway (the Drill 5 deadline pattern).
//
// The sequence is:
//  1. Mark closed, close the queue (same as Stages 1-3).
//  2. A helper goroutine runs the three-step drain:
//     a. s.wg.Wait()            — all workers finish
//     b. close(s.stats.results) — tells the pipeline no more outcomes
//     c. <-s.stats.done         — pipeline goroutine has exited
//     Then the helper signals that everything is clean.
//  3. select on the helper's signal vs time.After(s.cfg.ShutdownTimeout).
//
// TODO(you):
//   - create a "done" channel (chan struct{})
//   - launch a goroutine that runs steps a-b-c above, then closes done
//   - select on <-done (clean exit) vs <-time.After(s.cfg.ShutdownTimeout)
//     (deadline exceeded — log a warning and return anyway)
func (s *Service) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	close(s.queue)
	s.mu.Unlock()

	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(s.stats.results)
		<-s.stats.done
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(s.cfg.ShutdownTimeout):
		log.Printf("Close: shutdown timeout exceeded (%v)", s.cfg.ShutdownTimeout)
	}
}
