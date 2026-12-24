package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
)

// UnknownSku reports a sku that Pricing does not know.
type UnknownSku struct{ Sku string }

func (e *UnknownSku) Error() string { return "unknown " + e.Sku }

// OutOfStock reports a quantity that exceeds the stock of a sku.
type OutOfStock struct {
	Sku  string
	Left int
}

func (e *OutOfStock) Error() string { return fmt.Sprintf("only %d %s left", e.Left, e.Sku) }

// Pricing prices skus and checks their stock.
type Pricing struct{}

func (Pricing) price(sku string) (int, error) {
	switch sku {
	case "pen":
		return 3, nil
	case "pad":
		return 7, nil
	case "ink":
		return 12, nil
	}
	return 0, &UnknownSku{sku}
}

func (Pricing) check(sku string, qty int) error {
	var have int
	switch sku {
	case "pen":
		have = 10
	case "pad":
		have = 2
	case "ink":
		have = 5
	default:
		return &UnknownSku{sku}
	}
	if qty > have {
		return &OutOfStock{sku, have}
	}
	return nil
}

// Orders totals orders through Pricing.
type Orders struct{ pricing Pricing }

func (o Orders) total(skus []string, qtys []int) (int, error) {
	amounts := make([]int, len(skus))
	errs := make([]error, len(skus))
	var wg sync.WaitGroup
	for i := range skus {
		wg.Go(func() {
			if errs[i] = o.pricing.check(skus[i], qtys[i]); errs[i] != nil {
				return
			}
			p, err := o.pricing.price(skus[i])
			amounts[i], errs[i] = p*qtys[i], err
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return 0, err
	}
	sum := 0
	for _, a := range amounts {
		sum += a
	}
	return sum, nil
}

func solve() string {
	skus := [][]string{{"pen", "pad"}, {"pad"}, {"ink", "glue"}, {"pen", "ink"}}
	qtys := [][]int{{4, 1}, {3}, {1, 1}, {10, 5}}
	var lines []string
	for i := range skus {
		t, err := Orders{}.total(skus[i], qtys[i])
		var out *OutOfStock
		var unk *UnknownSku
		switch {
		case errors.As(err, &out):
			lines = append(lines, fmt.Sprintf("order %d: only %d %s left", i, out.Left, out.Sku))
		case errors.As(err, &unk):
			lines = append(lines, fmt.Sprintf("order %d: unknown %s", i, unk.Sku))
		default:
			lines = append(lines, fmt.Sprintf("order %d: total %d", i, t))
		}
	}
	return strings.Join(lines, "\n")
}

func serveTotal(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Skus []string `json:"skus"`
		Qtys []int    `json:"qtys"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Skus) != len(body.Qtys) {
		http.Error(w, "malformed order", http.StatusBadRequest)
		return
	}
	t, err := Orders{}.total(body.Skus, body.Qtys)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintln(w, t)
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
	http.HandleFunc("POST /solution/Orders/total", serveTotal)
	port := os.Getenv("ORDERS_PORT")
	if port == "" {
		port = "7824"
	}
	log.Fatal(http.ListenAndServe("127.0.0.1:"+port, nil))
}
