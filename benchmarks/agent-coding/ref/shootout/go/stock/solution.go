package main

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Status is the stock level of an item.
type Status int

// The stock levels.
const (
	OK Status = iota
	LOW
	EMPTY
)

func (s Status) String() string { return [...]string{"OK", "LOW", "EMPTY"}[s] }

func status(n int) Status {
	switch {
	case n == 0:
		return EMPTY
	case n < 3:
		return LOW
	}
	return OK
}

// Missing reports an unknown item.
type Missing struct{ Name string }

func (e *Missing) Error() string { return "no " + e.Name }

// Overdraw reports a withdrawal that exceeds the count on hand.
type Overdraw struct {
	Name       string
	Want, Have int
}

func (e *Overdraw) Error() string { return fmt.Sprintf("%s wants %d, has %d", e.Name, e.Want, e.Have) }

func take(stock map[string]int, name string, qty int) (map[string]int, error) {
	have, ok := stock[name]
	if !ok {
		return nil, &Missing{name}
	}
	if qty > have {
		return nil, &Overdraw{name, qty, have}
	}
	next := maps.Clone(stock)
	next[name] = have - qty
	return next, nil
}

// run applies the withdrawals in order, appends a line to lines for each failed one, and returns the
// final stock with the lines.
func run(stock map[string]int, names []string, qtys []int, lines []string) (map[string]int, []string) {
	for i, name := range names {
		next, err := take(stock, name, qtys[i])
		var m *Missing
		var o *Overdraw
		switch {
		case errors.As(err, &m):
			lines = append(lines, fmt.Sprintf("line %d: no %s", i, m.Name))
		case errors.As(err, &o):
			lines = append(lines, fmt.Sprintf("line %d: %s wants %d, has %d", i, o.Name, o.Want, o.Have))
		default:
			stock = next
		}
	}
	return stock, lines
}

func solve() string {
	stock := map[string]int{"nail": 5, "screw": 4}
	stock, lines := run(stock, []string{"nail", "glue", "screw", "nail", "screw"}, []int{2, 1, 9, 3, 2}, nil)
	for _, name := range slices.Sorted(maps.Keys(stock)) {
		n := stock[name]
		lines = append(lines, fmt.Sprintf("%s %d %s", name, n, status(n)))
	}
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
