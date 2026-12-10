// Package vending is a coin-operated vending machine.
//
// Interview prompt:
//
//	"Design a vending machine. Customers insert coins, select an item, get the
//	 item plus change, or cancel and get a refund. Staff restock it. The
//	 machine behaves DIFFERENTLY depending on what state it is in. Use the
//	 State pattern. It runs in a busy station, so many goroutines may call it
//	 at once."
//
// States and what each action does:
//
//	                 | InsertCoin            | Select(code)                      | Cancel
//	-----------------+-----------------------+-----------------------------------+---------------------
//	idle             | add money → has_money | ErrNoMoney                        | ErrNoMoney
//	has_money        | add money             | sell (rules below) or keep money  | refund all → idle
//	sold_out         | ErrSoldOut (reject)   | ErrSoldOut                        | ErrNoMoney
//
// Select rules in has_money (checked in this order):
//   - unknown code               → ErrUnknownItem,       stay has_money, money kept
//   - that item has Qty 0        → ErrItemSoldOut,       stay has_money, money kept
//   - balance < price            → ErrInsufficientFunds, stay has_money, money kept
//   - otherwise: Qty--, return change (balance - price), balance = 0,
//     then go to idle, or sold_out if EVERY item now has Qty 0.
//
// Other rules:
//   - InsertCoin(amount <= 0) → ErrInvalidAmount in any state.
//   - Restock(code, qty): qty <= 0 → ErrInvalidAmount; unknown code →
//     ErrUnknownItem. Otherwise add stock. sold_out → idle. A customer's
//     money in has_money must NOT be lost by a restock.
//   - NewMachine starts idle, or sold_out if every item has Qty 0. It must
//     not share the caller's map (Drill 3's encapsulation lesson).
//   - State() returns "idle", "has_money" or "sold_out" ("maintenance" in Part B).
//
// Parts:
//
//	A: the State pattern (machine_test.go)
//	B: add a maintenance state (commented tests at the bottom of machine_test.go)
//	C: concurrency, money is never created or destroyed (concurrency_test.go)
package vending

import (
	"errors"
	"sync"
)

var (
	ErrInvalidAmount     = errors.New("vending: amount must be positive")
	ErrNoMoney           = errors.New("vending: insert money first")
	ErrSoldOut           = errors.New("vending: machine is sold out")
	ErrUnknownItem       = errors.New("vending: unknown item")
	ErrItemSoldOut       = errors.New("vending: item sold out")
	ErrInsufficientFunds = errors.New("vending: insufficient funds")
	ErrMaintenance       = errors.New("vending: machine in maintenance")     // Part B
	ErrNotInMaintenance  = errors.New("vending: machine not in maintenance") // Part B
)

var errNotImplemented = errors.New("not implemented")

// Item is one product slot. Price is in paise/cents (int64: never float for money).
type Item struct {
	Name  string
	Price int64
	Qty   int
}

// Machine is the "context" in the State pattern.
type Machine struct {
	mu      sync.Mutex
	state   state
	balance int64
	items   map[string]Item
}

func NewMachine(items map[string]Item) *Machine {

	for _, item := range items {
		if item.Price <= 0 {
			panic("vending: item price must be positive")
		}
		if item.Qty < 0 {
			panic("vending: item quantity must be non-negative")
		}
	}

	m := &Machine{
		items: make(map[string]Item, len(items)),
	}
	for code, item := range items {
		m.items[code] = item
	}

	if m.isSoldOut() {
		m.state = &soldOutState{}
	} else {
		m.state = &idleState{}
	}
	return m
}

func (m *Machine) InsertCoin(amount int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if amount <= 0 {
		return ErrInvalidAmount
	}
	return m.state.insertCoin(m, amount)
}

// Select buys the item with this code and returns the change.
func (m *Machine) Select(code string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.state.selectItem(m, code)
}

// Cancel returns all inserted money.
func (m *Machine) Cancel() (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state.cancel(m)
}

func (m *Machine) Restock(code string, qty int) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if qty <= 0 {
		return ErrInvalidAmount
	}

	if item, ok := m.items[code]; ok {
		item.Qty += qty
		m.items[code] = item

		if _, ok := m.state.(*soldOutState); ok {
			m.state = &idleState{}
		}

		return nil
	}
	return ErrUnknownItem
}

func (m *Machine) State() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state.name()
}

func (m *Machine) Balance() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.balance
}

func (m *Machine) Stock(code string) int {
	m.mu.Lock()
	defer m.mu.Unlock()

	if item, ok := m.items[code]; ok {
		return item.Qty
	}
	return 0
}

func (m *Machine) isSoldOut() bool {
	for _, item := range m.items {
		if item.Qty > 0 {
			return false
		}
	}
	return true
}

func (m *Machine) EnterMaintenance() (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.state.(*maintenanceState); ok {
		return 0, ErrMaintenance
	}

	m.state = &maintenanceState{}

	//refund all money if any
	var refund int64 = m.balance
	m.balance = 0

	return refund, nil
}

func (m *Machine) ExitMaintenance() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.state.(*maintenanceState); !ok {
		return ErrNotInMaintenance
	}

	if m.isSoldOut() {
		m.state = &soldOutState{}
	} else {
		m.state = &idleState{}
	}
	return nil
}
