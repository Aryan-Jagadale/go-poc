package main

import (
	"context"
	"log"
	"math/rand/v2"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	svc := NewService(Config{
		Process: func(ctx context.Context, p Payment) error {
			time.Sleep(time.Duration(100+rand.IntN(400)) * time.Millisecond)
			log.Printf("processed %s %d (%s)", p.MerchantID, p.Amount, p.IdempotencyKey)
			return nil
		},
	})
	svc.Start()

	srv := &http.Server{
		Addr:    ":8080",
		Handler: svc.Handler(),
	}

	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		<-sigCh
		log.Println("shutting down...")
		srv.Close()
		svc.Close()
	}()

	log.Println("listening on :8080")
	if err := srv.ListenAndServe(); err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
