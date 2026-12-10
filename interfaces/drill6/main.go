package main

import (
	"fmt"

	"drill6/vending"
)

func main() {
	m := vending.NewMachine(map[string]vending.Item{
		"A": {Name: "Chips", Price: 25, Qty: 2},
		"B": {Name: "Soda", Price: 10, Qty: 1},
	})
	fmt.Println("state:", m.State())
	fmt.Println(m.InsertCoin(30))
	fmt.Println("state:", m.State())
	fmt.Println(m.Select("A"))
	fmt.Println("state:", m.State())
}
