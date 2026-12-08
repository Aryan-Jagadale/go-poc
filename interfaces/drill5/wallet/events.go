package wallet

import (
	"fmt"
)

// Part B: `any` and type switches.

// Deposited is recorded when money goes into a wallet.
type Deposited struct {
	WalletID string
	Amount   int64
}

// Withdrawn is recorded when money leaves a wallet.
type Withdrawn struct {
	WalletID string
	Amount   int64
}

// Describe returns a one-line description of ev for the audit log.
//
// TODO: implement with a type switch. Rules:
//   - Deposited → "deposit 500 to w1"
//   - Withdrawn → "withdraw 200 from w1"
//   - any other value that has a `String() string` method → its String()
//   - nil → "nil event"
//   - anything else → "unknown event of type <T>"  (hint: %T)
func Describe(ev any) string {
	switch e := ev.(type) {
	case Deposited:
		return fmt.Sprintf("deposit %d to %s", e.Amount, e.WalletID)
	case Withdrawn:
		return fmt.Sprintf("withdraw %d from %s", e.Amount, e.WalletID)
	case fmt.Stringer:
		return e.String()
	case nil:
		return "nil event"
	default:
		return fmt.Sprintf("unknown event of type %T", ev)
	}

}
