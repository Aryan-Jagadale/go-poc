package vending_test

import (
	"errors"
	"testing"

	"drill6/vending"
)

// newTestMachine: A costs 25 (2 left), B costs 10 (1 left).
func newTestMachine() *vending.Machine {
	return vending.NewMachine(map[string]vending.Item{
		"A": {Name: "Chips", Price: 25, Qty: 2},
		"B": {Name: "Soda", Price: 10, Qty: 1},
	})
}

func wantState(t *testing.T, m *vending.Machine, want string) {
	t.Helper()
	if got := m.State(); got != want {
		t.Fatalf("State() = %q, want %q", got, want)
	}
}

// ------------------------------------------------------------ Part A

func TestStartsIdle(t *testing.T) {
	m := newTestMachine()
	wantState(t, m, "idle")
	if m.Balance() != 0 {
		t.Fatalf("Balance() = %d, want 0", m.Balance())
	}
}

func TestStartsSoldOutWhenEmpty(t *testing.T) {
	m := vending.NewMachine(map[string]vending.Item{"A": {Name: "Chips", Price: 25, Qty: 0}})
	wantState(t, m, "sold_out")
}

func TestInsertCoinMovesToHasMoney(t *testing.T) {
	m := newTestMachine()
	if err := m.InsertCoin(10); err != nil {
		t.Fatalf("InsertCoin(10) = %v", err)
	}
	wantState(t, m, "has_money")
	if err := m.InsertCoin(5); err != nil {
		t.Fatalf("second InsertCoin(5) = %v", err)
	}
	wantState(t, m, "has_money")
	if m.Balance() != 15 {
		t.Fatalf("Balance() = %d, want 15", m.Balance())
	}
}

func TestInsertInvalidAmount(t *testing.T) {
	m := newTestMachine()
	for _, amt := range []int64{0, -5} {
		if err := m.InsertCoin(amt); !errors.Is(err, vending.ErrInvalidAmount) {
			t.Fatalf("InsertCoin(%d) = %v, want ErrInvalidAmount", amt, err)
		}
	}
	wantState(t, m, "idle")
}

func TestSelectWithoutMoney(t *testing.T) {
	m := newTestMachine()
	if _, err := m.Select("A"); !errors.Is(err, vending.ErrNoMoney) {
		t.Fatalf("Select without money = %v, want ErrNoMoney", err)
	}
	wantState(t, m, "idle")
	if m.Stock("A") != 2 {
		t.Fatalf("Stock(A) = %d, want 2", m.Stock("A"))
	}
}

func TestBuyGivesChange(t *testing.T) {
	m := newTestMachine()
	_ = m.InsertCoin(10)
	_ = m.InsertCoin(20)
	change, err := m.Select("A")
	if err != nil {
		t.Fatalf("Select(A) = %v", err)
	}
	if change != 5 {
		t.Fatalf("change = %d, want 5", change)
	}
	if m.Stock("A") != 1 {
		t.Fatalf("Stock(A) = %d, want 1", m.Stock("A"))
	}
	if m.Balance() != 0 {
		t.Fatalf("Balance() after sale = %d, want 0", m.Balance())
	}
	wantState(t, m, "idle")
}

func TestSelectInsufficientFundsKeepsMoney(t *testing.T) {
	m := newTestMachine()
	_ = m.InsertCoin(10)
	if _, err := m.Select("A"); !errors.Is(err, vending.ErrInsufficientFunds) {
		t.Fatalf("Select(A) with 10 = %v, want ErrInsufficientFunds", err)
	}
	wantState(t, m, "has_money")
	if m.Balance() != 10 {
		t.Fatalf("Balance() = %d, want 10 (money must not vanish)", m.Balance())
	}
	if m.Stock("A") != 2 {
		t.Fatalf("Stock(A) = %d, want 2", m.Stock("A"))
	}
}

func TestSelectUnknownItem(t *testing.T) {
	m := newTestMachine()
	_ = m.InsertCoin(50)
	if _, err := m.Select("Z"); !errors.Is(err, vending.ErrUnknownItem) {
		t.Fatalf("Select(Z) = %v, want ErrUnknownItem", err)
	}
	wantState(t, m, "has_money")
	if m.Balance() != 50 {
		t.Fatalf("Balance() = %d, want 50", m.Balance())
	}
}

func TestSelectItemSoldOutButMachineNot(t *testing.T) {
	m := newTestMachine()
	_ = m.InsertCoin(10)
	if _, err := m.Select("B"); err != nil { // buys the only B
		t.Fatalf("Select(B) = %v", err)
	}
	_ = m.InsertCoin(10)
	if _, err := m.Select("B"); !errors.Is(err, vending.ErrItemSoldOut) {
		t.Fatalf("Select(B) again = %v, want ErrItemSoldOut", err)
	}
	// A is still in stock, so the MACHINE is not sold out.
	wantState(t, m, "has_money")
	if m.Balance() != 10 {
		t.Fatalf("Balance() = %d, want 10", m.Balance())
	}
}

func TestCancelRefunds(t *testing.T) {
	m := newTestMachine()
	_ = m.InsertCoin(10)
	_ = m.InsertCoin(5)
	refund, err := m.Cancel()
	if err != nil || refund != 15 {
		t.Fatalf("Cancel() = %d, %v, want 15, nil", refund, err)
	}
	wantState(t, m, "idle")
	if m.Balance() != 0 {
		t.Fatalf("Balance() after cancel = %d, want 0", m.Balance())
	}
}

func TestCancelWithoutMoney(t *testing.T) {
	m := newTestMachine()
	if refund, err := m.Cancel(); !errors.Is(err, vending.ErrNoMoney) || refund != 0 {
		t.Fatalf("Cancel() = %d, %v, want 0, ErrNoMoney", refund, err)
	}
	wantState(t, m, "idle")
}

func TestLastItemMakesMachineSoldOut(t *testing.T) {
	m := vending.NewMachine(map[string]vending.Item{"B": {Name: "Soda", Price: 10, Qty: 1}})
	_ = m.InsertCoin(10)
	if _, err := m.Select("B"); err != nil {
		t.Fatalf("Select(B) = %v", err)
	}
	wantState(t, m, "sold_out")

	// A sold-out machine rejects coins instead of swallowing them.
	if err := m.InsertCoin(10); !errors.Is(err, vending.ErrSoldOut) {
		t.Fatalf("InsertCoin when sold out = %v, want ErrSoldOut", err)
	}
	if m.Balance() != 0 {
		t.Fatalf("Balance() = %d, want 0", m.Balance())
	}
	if _, err := m.Select("B"); !errors.Is(err, vending.ErrSoldOut) {
		t.Fatalf("Select when sold out = %v, want ErrSoldOut", err)
	}

	// Restocking brings it back.
	if err := m.Restock("B", 3); err != nil {
		t.Fatalf("Restock(B, 3) = %v", err)
	}
	wantState(t, m, "idle")
	if m.Stock("B") != 3 {
		t.Fatalf("Stock(B) = %d, want 3", m.Stock("B"))
	}
}

func TestRestockKeepsCustomerMoney(t *testing.T) {
	m := newTestMachine()
	_ = m.InsertCoin(10)
	if err := m.Restock("A", 1); err != nil {
		t.Fatalf("Restock(A, 1) = %v", err)
	}
	wantState(t, m, "has_money")
	if m.Balance() != 10 {
		t.Fatalf("Balance() = %d, want 10", m.Balance())
	}
}

func TestRestockErrors(t *testing.T) {
	m := newTestMachine()
	if err := m.Restock("A", 0); !errors.Is(err, vending.ErrInvalidAmount) {
		t.Fatalf("Restock(A, 0) = %v, want ErrInvalidAmount", err)
	}
	if err := m.Restock("Z", 1); !errors.Is(err, vending.ErrUnknownItem) {
		t.Fatalf("Restock(Z, 1) = %v, want ErrUnknownItem", err)
	}
}

func TestNewMachineCopiesInventory(t *testing.T) {
	items := map[string]vending.Item{"A": {Name: "Chips", Price: 25, Qty: 2}}
	m := vending.NewMachine(items)
	items["A"] = vending.Item{Name: "Chips", Price: 1, Qty: 999} // caller changes THEIR map
	if m.Stock("A") != 2 {
		t.Fatalf("Stock(A) = %d after caller edited their map, want 2", m.Stock("A"))
	}
}

// ------------------------------------------------------------ Part B
// Uncomment when you reach Part B. It needs two NEW methods on *Machine:
//   EnterMaintenance() (refund int64, err error)
//   ExitMaintenance() error
// Notice which files you have to touch to add one state.

func TestMaintenance(t *testing.T) {
	m := newTestMachine()
	_ = m.InsertCoin(20)

	// Entering maintenance refunds the customer's money.
	refund, err := m.EnterMaintenance()
	if err != nil || refund != 20 {
		t.Fatalf("EnterMaintenance() = %d, %v, want 20, nil", refund, err)
	}
	wantState(t, m, "maintenance")
	if m.Balance() != 0 {
		t.Fatalf("Balance() = %d, want 0", m.Balance())
	}

	// Customers are blocked.
	if err := m.InsertCoin(10); !errors.Is(err, vending.ErrMaintenance) {
		t.Fatalf("InsertCoin in maintenance = %v, want ErrMaintenance", err)
	}
	if _, err := m.Select("A"); !errors.Is(err, vending.ErrMaintenance) {
		t.Fatalf("Select in maintenance = %v, want ErrMaintenance", err)
	}
	if _, err := m.Cancel(); !errors.Is(err, vending.ErrMaintenance) {
		t.Fatalf("Cancel in maintenance = %v, want ErrMaintenance", err)
	}
	if _, err := m.EnterMaintenance(); !errors.Is(err, vending.ErrMaintenance) {
		t.Fatalf("EnterMaintenance twice = %v, want ErrMaintenance", err)
	}

	// Staff can restock during maintenance, and it stays in maintenance.
	if err := m.Restock("B", 5); err != nil {
		t.Fatalf("Restock in maintenance = %v", err)
	}
	wantState(t, m, "maintenance")

	if err := m.ExitMaintenance(); err != nil {
		t.Fatalf("ExitMaintenance() = %v", err)
	}
	wantState(t, m, "idle")
	if err := m.ExitMaintenance(); !errors.Is(err, vending.ErrNotInMaintenance) {
		t.Fatalf("ExitMaintenance twice = %v, want ErrNotInMaintenance", err)
	}
}

func TestExitMaintenanceWhenEmptyGoesSoldOut(t *testing.T) {
	m := vending.NewMachine(map[string]vending.Item{"A": {Name: "Chips", Price: 25, Qty: 0}})
	if _, err := m.EnterMaintenance(); err != nil {
		t.Fatalf("EnterMaintenance() from sold_out = %v", err)
	}
	if err := m.ExitMaintenance(); err != nil {
		t.Fatalf("ExitMaintenance() = %v", err)
	}
	wantState(t, m, "sold_out")
}
