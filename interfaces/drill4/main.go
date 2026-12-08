package main

import (
	"context"
	"fmt"
	"time"

	"drill4/bank"
	"drill4/payments"
)

// main is the composition root: the only place that picks the REAL bank.
func main() {
	client := bank.NewClient("https://bank.example")
	p := payments.NewProcessor(client, payments.Config{PerTryTimeout: 2 * time.Second, MaxAttempts: 3})

	r, err := p.Pay(context.Background(), payments.Payment{ID: "p1", AccountID: "acc-1", Amount: 500})
	fmt.Println(r, err)
}
