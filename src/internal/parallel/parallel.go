// Package parallel runs the independent parts of a compiler stage on every processor.
package parallel

import (
	"runtime"
	"sync"
	"sync/atomic"
)

// Do calls part for each index below n from at most one goroutine per processor and returns after every call.
func Do(n int, part func(i int)) {
	workers := min(n, runtime.GOMAXPROCS(0))
	if workers < 2 {
		for i := range n {
			part(i)
		}
		return
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for i := int(next.Add(1)) - 1; i < n; i = int(next.Add(1)) - 1 {
				part(i)
			}
		})
	}
	wg.Wait()
}
