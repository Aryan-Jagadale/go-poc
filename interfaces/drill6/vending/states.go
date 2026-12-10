package vending

// TODO: your State design goes here.
//
// Before writing code, answer the design question in chat:
//
//	Which interface(s) will you create, where will each live, and why?
type state interface {
	insertCoin(m *Machine, amount int64) error
	selectItem(m *Machine, code string) (int64, error)
	cancel(m *Machine) (int64, error)
	// maintenance(m *Machine, code string, qty int) error
	name() string
}

type idleState struct{}

func (s *idleState) insertCoin(m *Machine, amount int64) error {

	m.balance += amount
	m.state = &hasMoneyState{}
	return nil
}

func (s *idleState) selectItem(m *Machine, code string) (int64, error) {
	return 0, ErrNoMoney
}

func (s *idleState) cancel(m *Machine) (int64, error) {
	return 0, ErrNoMoney
}

func (s *idleState) name() string {
	return "idle"
}

type hasMoneyState struct{}

func (s *hasMoneyState) insertCoin(m *Machine, amount int64) error {
	m.balance += amount
	return nil
}

func (s *hasMoneyState) selectItem(m *Machine, code string) (int64, error) {
	if _, ok := m.items[code]; !ok {
		return 0, ErrUnknownItem
	}
	item := m.items[code]

	if item.Qty == 0 {
		return 0, ErrItemSoldOut
	}
	if m.balance < item.Price {
		return 0, ErrInsufficientFunds
	}
	m.balance -= item.Price
	item.Qty--

	m.items[code] = item
	// If the machine is sold out after this purchase, transition to soldOutState.
	if m.isSoldOut() {
		m.state = &soldOutState{}
	} else {
		m.state = &idleState{}
	}
	change := m.balance
	m.balance = 0
	return change, nil
}

func (s *hasMoneyState) cancel(m *Machine) (int64, error) {
	coins := m.balance
	m.balance = 0
	m.state = &idleState{}
	return coins, nil
}

func (s *hasMoneyState) name() string {
	return "has_money"
}

type soldOutState struct{}

func (s *soldOutState) insertCoin(m *Machine, amount int64) error {
	return ErrSoldOut
}

func (s *soldOutState) selectItem(m *Machine, code string) (int64, error) {
	return 0, ErrSoldOut
}

func (s *soldOutState) cancel(m *Machine) (int64, error) {
	m.balance = 0
	m.state = &soldOutState{}
	return 0, ErrNoMoney
}

func (s *soldOutState) name() string {
	return "sold_out"
}

type maintenanceState struct{}

func (s *maintenanceState) insertCoin(m *Machine, amount int64) error {
	return ErrMaintenance
}

func (s *maintenanceState) selectItem(m *Machine, code string) (int64, error) {
	return 0, ErrMaintenance
}

func (s *maintenanceState) cancel(m *Machine) (int64, error) {
	return 0, ErrMaintenance
}

func (s *maintenanceState) name() string {
	return "maintenance"
}
