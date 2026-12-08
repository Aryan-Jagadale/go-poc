package main

import (
	"fmt"

	"drill5/wallet"
)

func main() {
	repo := wallet.NewMemoryRepo()
	a, b := wallet.NewWallet("a", "alice"), wallet.NewWallet("b", "bob")
	_ = a.Deposit(1000)
	_ = repo.Save(a)
	_ = repo.Save(b)
	_ = repo.Count()

	svc := wallet.NewService(repo, &wallet.EmailNotifier{From: "noreply@wallet.example"})
	fmt.Println(svc.Transfer("a", "b", 300))
}
