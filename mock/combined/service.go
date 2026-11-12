package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")
	errQueueFull      = errors.New("queue full")
	errClosed         = errors.New("service closed")
)

// Payment is the body of POST /payments.
type Payment struct {
	MerchantID     string `json:"merchant_id"`
	Amount         int64  `json:"amount"`
	IdempotencyKey string `json:"idempotency_key"`
}

// Config: zero values fall back to defaults in NewService.
type Config struct {
	Workers   int // default 4
	QueueSize int // default 20
	RateLimit int // tokens/sec per merchant, also the bucket capacity; default 5

	// Process does the actual work for one payment. Stage 1 tests inject it.
	// When nil, it defaults to s.processPayment (Stage 2+).
	Process func(ctx context.Context, p Payment) error

	// Stage 2 dependencies. nil = the fakes in fakes.go.
	Fraud      Checker
	KYC        Checker
	LoadConfig ConfigLoader
	ConfigTTL  time.Duration // default 30s

	// Stage 3 dependencies.
	Charge     ChargeFunc // default fakeCharge
	MaxRetries int        // default 3

	// Stage 4.
	ShutdownTimeout time.Duration // default 15s
}

type Service struct {
	cfg     Config
	queue   chan Payment
	limiter *limiter
	configs *configCache
	idem    *idempotencyMap
	ledger  *Ledger
	dlq     *DLQ
	stats   *statsCollector

	wg     sync.WaitGroup // tracks worker goroutines
	mu     sync.Mutex     // guards closed
	closed bool
}

func NewService(cfg Config) *Service {
	if cfg.Workers <= 0 {
		cfg.Workers = 4
	}
	if cfg.QueueSize <= 0 {
		cfg.QueueSize = 20
	}
	if cfg.RateLimit <= 0 {
		cfg.RateLimit = 5
	}
	if cfg.Fraud == nil {
		cfg.Fraud = fakeFraudCheck
	}
	if cfg.KYC == nil {
		cfg.KYC = fakeKYCCheck
	}
	if cfg.LoadConfig == nil {
		cfg.LoadConfig = fakeLoadConfig
	}
	if cfg.ConfigTTL <= 0 {
		cfg.ConfigTTL = 30 * time.Second
	}
	if cfg.Charge == nil {
		cfg.Charge = fakeCharge
	}
	if cfg.MaxRetries <= 0 {
		cfg.MaxRetries = 3
	}
	if cfg.ShutdownTimeout <= 0 {
		cfg.ShutdownTimeout = 15 * time.Second
	}
	s := &Service{
		cfg:     cfg,
		queue:   make(chan Payment, cfg.QueueSize),
		limiter: newLimiter(cfg.RateLimit),
		configs: newConfigCache(cfg.LoadConfig, cfg.ConfigTTL),
		idem:    newIdempotencyMap(),
		ledger:  NewLedger(),
		dlq:     &DLQ{},
		stats:   newStatsCollector(cfg.QueueSize + cfg.Workers),
	}
	s.ledger.Credit("customer", 1_000_000_000) // pre-fund the customer account
	if s.cfg.Process == nil {
		s.cfg.Process = s.processPayment
	}
	return s
}

func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/payments", s.handlePayments)
	mux.HandleFunc("/stats", s.handleStats)
	return mux
}

func (s *Service) handlePayments(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var p Payment
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if p.MerchantID == "" || p.IdempotencyKey == "" || p.Amount <= 0 {
		http.Error(w, "merchant_id, idempotency_key and a positive amount are required", http.StatusBadRequest)
		return
	}

	if !s.limiter.allow(p.MerchantID) {
		http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
		return
	}

	switch err := s.enqueue(p); {
	case err == nil:
		w.WriteHeader(http.StatusAccepted)
	case errors.Is(err, errQueueFull):
		http.Error(w, "queue full", http.StatusTooManyRequests)
	case errors.Is(err, errClosed):
		http.Error(w, "shutting down", http.StatusServiceUnavailable)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (s *Service) handleStats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(s.stats.snapshot())
}
