// Command loadclient measures the orders server of the agent coding benchmark.
// It sends valid orders at each -c concurrency and a quarter failing orders at each -f.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// order is a request body with its expected total, which is -1 for an order that fails.
type order struct {
	body  string
	total int
}

var valid = []order{
	{`{"skus": ["pen", "pad"], "qtys": [4, 1]}`, 19},
	{`{"skus": ["pen", "ink"], "qtys": [10, 5]}`, 90},
	{`{"skus": ["pen", "pad", "ink"], "qtys": [1, 2, 3]}`, 53},
	{`{"skus": ["ink"], "qtys": [2]}`, 24},
}

var mixed = []order{
	valid[0], valid[1], valid[2],
	{`{"skus": ["bolt", "pen", "ink"], "qtys": [1, 1, 1]}`, -1},
	valid[3], valid[0], valid[1],
	{`{"skus": ["pen", "pad", "ink"], "qtys": [1, 3, 1]}`, -1},
	valid[2], valid[3], valid[0],
	{`{"skus": ["pen", "ink", "pad", "ink"], "qtys": [1, 1, 1, 6]}`, -1},
}

const warmup = 50

// main measures each concurrency and prints the failures, p50, p99, and rps.
func main() {
	url := flag.String("url", "http://127.0.0.1:7824/solution/Orders/total", "endpoint of Orders.total")
	n := flag.Int("n", 1000, "requests per concurrency")
	levels := flag.String("c", "1,16", "comma-separated concurrency levels of valid orders")
	failing := flag.String("f", "16", "comma-separated concurrency levels of the mix with failing orders")
	flag.Parse()
	client := &http.Client{
		Timeout:   10 * time.Second,
		Transport: &http.Transport{MaxIdleConnsPerHost: 64},
	}
	measure(client, *url, *n, *levels, valid, "")
	measure(client, *url, *n, *failing, mixed, "f")
}

// measure prints one line per concurrency of levels, with the suffix after the concurrency.
func measure(client *http.Client, url string, n int, levels string, orders []order, suffix string) {
	if levels == "" {
		return
	}
	for _, s := range strings.Split(levels, ",") {
		c, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil || c < 1 {
			fmt.Fprintf(os.Stderr, "loadclient: bad concurrency %q\n", s)
			os.Exit(2)
		}
		run(client, url, orders, warmup, c)
		r := run(client, url, orders, n, c)
		fmt.Printf("c=%d%s n=%d failed=%d p50_ms=%.3f p99_ms=%.3f rps=%.0f\n",
			c, suffix, n, r.failed, ms(r.percentile(50)), ms(r.percentile(99)), float64(n)/r.elapsed.Seconds())
	}
}

// result holds the measurements of one run.
type result struct {
	latencies []time.Duration
	failed    int64
	elapsed   time.Duration
}

// percentile returns the p-th percentile latency by the nearest-rank method.
func (r result) percentile(p int) time.Duration {
	if len(r.latencies) == 0 {
		return 0
	}
	i := (p*len(r.latencies) + 99) / 100
	return r.latencies[max(i-1, 0)]
}

// run sends n requests of the orders in turn from c workers and returns the sorted latencies.
func run(client *http.Client, url string, orders []order, n, c int) result {
	latencies := make([]time.Duration, n)
	var next, failed atomic.Int64
	var wg sync.WaitGroup
	start := time.Now()
	for range c {
		wg.Go(func() {
			for {
				i := int(next.Add(1)) - 1
				if i >= n {
					return
				}
				t := time.Now()
				if !send(client, url, orders[i%len(orders)]) {
					failed.Add(1)
				}
				latencies[i] = time.Since(t)
			}
		})
	}
	wg.Wait()
	r := result{latencies: latencies, failed: failed.Load(), elapsed: time.Since(start)}
	slices.Sort(r.latencies)
	return r
}

// send posts one order and reports whether the server gave its expected answer.
func send(client *http.Client, url string, o order) bool {
	resp, err := client.Post(url, "application/json", bytes.NewBufferString(o.body))
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return false
	}
	if o.total < 0 {
		return resp.StatusCode >= 400 && resp.StatusCode <= 599
	}
	got, err := strconv.ParseFloat(strings.TrimSpace(string(body)), 64)
	return resp.StatusCode == http.StatusOK && err == nil && got == float64(o.total)
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
