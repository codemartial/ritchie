package main

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Kind is the kind of a transaction.
type Kind int

// The transaction kinds.
const (
	DEPOSIT Kind = iota
	WITHDRAW
	TRANSFER
)

// Tx is one transaction.
type Tx struct {
	kind     Kind
	from, to string
	amount   int
}

// NoAccount reports an unknown account.
type NoAccount struct{ Name string }

func (e *NoAccount) Error() string { return "no account " + e.Name }

// Insufficient reports a withdrawal that exceeds the balance.
type Insufficient struct {
	Name  string
	Short int
}

func (e *Insufficient) Error() string { return fmt.Sprintf("%s short by %d", e.Name, e.Short) }

func deposit(book map[string]int, name string, amount int) error {
	if _, ok := book[name]; !ok {
		return &NoAccount{name}
	}
	book[name] += amount
	return nil
}

func withdraw(book map[string]int, name string, amount int) error {
	have, ok := book[name]
	if !ok {
		return &NoAccount{name}
	}
	if amount > have {
		return &Insufficient{name, amount - have}
	}
	book[name] = have - amount
	return nil
}

// apply applies tx to a copy of book and returns the copy, so a failure leaves book unchanged.
func apply(book map[string]int, tx Tx) (map[string]int, error) {
	next := maps.Clone(book)
	var err error
	switch tx.kind {
	case DEPOSIT:
		err = deposit(next, tx.from, tx.amount)
	case WITHDRAW:
		err = withdraw(next, tx.from, tx.amount)
	case TRANSFER:
		if err = withdraw(next, tx.from, tx.amount); err == nil {
			err = deposit(next, tx.to, tx.amount)
		}
	}
	if err != nil {
		return book, err
	}
	return next, nil
}

func solve() string {
	book := map[string]int{"ada": 100, "bo": 20, "cy": 0}
	txs := []Tx{
		{DEPOSIT, "cy", "", 15},
		{WITHDRAW, "bo", "", 25},
		{TRANSFER, "ada", "bo", 40},
		{TRANSFER, "ada", "zed", 1},
		{WITHDRAW, "dan", "", 5},
		{TRANSFER, "cy", "ada", 15},
	}
	var lines []string
	missing, short := 0, 0
	for i, tx := range txs {
		next, err := apply(book, tx)
		var na *NoAccount
		var in *Insufficient
		switch {
		case errors.As(err, &na):
			lines = append(lines, fmt.Sprintf("tx %d: no account %s", i, na.Name))
			missing++
		case errors.As(err, &in):
			lines = append(lines, fmt.Sprintf("tx %d: %s short by %d", i, in.Name, in.Short))
			short++
		}
		book = next
	}
	for _, name := range slices.Sorted(maps.Keys(book)) {
		lines = append(lines, fmt.Sprintf("%s %d", name, book[name]))
	}
	lines = append(lines, fmt.Sprintf("missing %d, short %d", missing, short))
	return strings.Join(lines, "\n")
}

func main() {
	total := 0
	var last string
	for range 100000 {
		last = solve()
		total += len(last)
	}
	fmt.Println(last)
	fmt.Printf("checksum %d\n", total)
}
