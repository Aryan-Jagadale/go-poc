package wallet_test

import (
	"testing"

	"drill5/wallet"
)

type frozen struct{ reason string }

func (f frozen) String() string { return "frozen: " + f.reason }

func TestDescribe(t *testing.T) {
	cases := []struct {
		name string
		ev   any
		want string
	}{
		{"deposited", wallet.Deposited{WalletID: "w1", Amount: 500}, "deposit 500 to w1"},
		{"withdrawn", wallet.Withdrawn{WalletID: "w2", Amount: 200}, "withdraw 200 from w2"},
		{"stringer", frozen{reason: "kyc pending"}, "frozen: kyc pending"},
		{"nil", nil, "nil event"},
		{"int", 42, "unknown event of type int"},
		{"pointer to Deposited", &wallet.Deposited{WalletID: "w1", Amount: 1}, "unknown event of type *wallet.Deposited"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := wallet.Describe(c.ev); got != c.want {
				t.Errorf("Describe(%#v) = %q, want %q", c.ev, got, c.want)
			}
		})
	}
}
