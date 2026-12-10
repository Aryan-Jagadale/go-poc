package vending_test

import (
	"sync"
	"sync/atomic"
	"testing"

	"drill6/vending"
)

// ------------------------------------------------------------ Part C
// Many customers and a staff member hit ONE machine at the same time.
// Run with: go test -race ./...
//
// The fintech invariant: money is never created or destroyed.
//   coins accepted == paid for items + change given + refunds + money still inside

func TestConcurrentCustomersConserveMoney(t *testing.T) {
	const startA, startB = 30, 30
	m := vending.NewMachine(map[string]vending.Item{
		"A": {Name: "Chips", Price: 10, Qty: startA},
		"B": {Name: "Soda", Price: 15, Qty: startB},
	})

	var coinsIn, changeOut, refunds atomic.Int64
	var wg sync.WaitGroup

	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			coin := int64(10 + 5*(i%3)) // 10, 15 or 20
			if err := m.InsertCoin(coin); err == nil {
				coinsIn.Add(coin)
			}
			code := "A"
			if i%2 == 0 {
				code = "B"
			}
			if change, err := m.Select(code); err == nil {
				changeOut.Add(change)
			}
			if i%5 == 0 {
				if r, err := m.Cancel(); err == nil {
					refunds.Add(r)
				}
			}
			_ = m.State() // readers run alongside writers
			_ = m.Balance()
			_ = m.Stock(code)
		}()
	}

	// Staff restocks while customers are buying.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 10; j++ {
			_ = m.Restock("A", 1)
		}
	}()

	wg.Wait()

	a, b := m.Stock("A"), m.Stock("B")
	if a < 0 || b < 0 {
		t.Fatalf("stock went negative: A=%d B=%d", a, b)
	}
	soldA := startA + 10 - a
	soldB := startB - b
	paid := int64(soldA)*10 + int64(soldB)*15

	in := coinsIn.Load()
	out := paid + changeOut.Load() + refunds.Load() + m.Balance()
	if in != out {
		t.Fatalf("money not conserved: coins in %d != paid %d + change %d + refunds %d + balance %d (= %d)",
			in, paid, changeOut.Load(), refunds.Load(), m.Balance(), out)
	}
}
