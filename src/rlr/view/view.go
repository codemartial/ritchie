// Package view implements the queries of a program over the records of the
// store: the binding of the arguments of a query call, the execution of its
// statement at one committed snapshot, and the cursors of the loops over its rows.
package view

import (
	"context"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"ritchie.dev/rlr"
	"ritchie.dev/rlr/store"
)

const DeadlineEnv = "RITCHIE_QUERY_DEADLINE"

// deadline returns the time within which a loop consumes the rows of a query call, which is 30 seconds unless the environment variable RITCHIE_QUERY_DEADLINE holds a positive duration in the form of the Go standard library.
func deadline() time.Duration {
	if d, err := time.ParseDuration(os.Getenv(DeadlineEnv)); err == nil && d > 0 {
		return d
	}
	return 30 * time.Second
}

const BatchEnv = "RITCHIE_QUERY_BATCH"

// batch returns the count of bytes of row text that a loop over a query fetches at a time, which is 65536 unless the environment variable RITCHIE_QUERY_BATCH holds a positive count.
func batch() int {
	if n, err := strconv.Atoi(os.Getenv(BatchEnv)); err == nil && n > 0 {
		return n
	}
	return 64 << 10
}

// scan is one loop over a query: the bound arguments of its call, and from its first fetch the cursor of its statement, the context that ends at its consumption deadline, and the decoded rows of its present batch.
type scan struct {
	mu      sync.Mutex
	bound   []any
	started bool
	done    bool
	cursor  *store.Cursor
	ctx     context.Context
	cancel  context.CancelFunc
}

// scans holds the loops over one query under the handles that the loops pass to the hidden methods.
type scans struct {
	mu   sync.Mutex
	last int64
	open map[int64]*scan
}

// add stores a scan and returns its handle.
func (s *scans) add(c *scan) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.last++
	s.open[s.last] = c
	return s.last
}

// get returns the scan of a handle, or nil when the scan has ended.
func (s *scans) get(handle any) *scan {
	s.mu.Lock()
	defer s.mu.Unlock()
	h, _ := handle.(int64)
	return s.open[h]
}

// end removes the scan of a handle, closes its cursor, and then releases its context, in this order because the release of the context of a statement in progress interrupts its connection, and the interruption would reach the next statement of that connection.
func (s *scans) end(handle any) {
	s.mu.Lock()
	h, _ := handle.(int64)
	c := s.open[h]
	delete(s.open, h)
	s.mu.Unlock()
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cursor != nil {
		c.cursor.Close()
		c.cancel()
	}
}

// idle reports whether the scan of a handle holds no cursor, because it has fetched no batch or has fetched its last row.
func (s *scans) idle(handle int64) bool {
	c := s.get(handle)
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.started || c.done
}

// expire ends the scan of a handle at its deadline unless the scan has fetched its last row, because such a scan holds no cursor and its loop ends without a failure.
func (s *scans) expire(handle int64) {
	if !s.idle(handle) {
		s.end(handle)
	}
}

// abandon removes the scan of a handle that holds no cursor, which is the scan of an iteration of an enclosing loop that the runtime prepared ahead and the loop did not run, or of a loop that fetched its last row and did not call close_.
func (s *scans) abandon(handle int64) {
	if s.idle(handle) {
		s.end(handle)
	}
}

// Statement is one query of a program as its unit executes it, where the text {N} in SQL stands for the rows of the N-th table, the parameter ?N is the JSON text of the N-th value that Bind returns for the arguments of a call, and Rows decodes the JSON array of the rows of a batch into one result.
type Statement struct {
	Tables []string
	SQL    string
	Bind   func(args []any) []any
	Rows   rlr.Decoder[[]any]
}

// Unit is the unit of one query over the store of the program.
type Unit struct {
	statement Statement
	st        *store.Store
}

// New returns the unit of a query, which executes no statement before Open gives it a store.
func New(s Statement) *Unit { return &Unit{statement: s} }

// Open gives the unit the store whose records its statement reads.
func (u *Unit) Open(st *store.Store) { u.st = st }

// Operations returns the methods that the unit serves and that the exposure gives no route, which execute the statement at once or through a cursor with the deadlines and the failures that Bind states.
func (u *Unit) Operations() []rlr.Method {
	s := u.statement
	return operations(func() *store.Store { return u.st }, s.Tables, s.SQL, s.Rows, func(args []any) ([]any, error) { return s.Bind(args), nil })
}

// operations returns the four methods of a query over the store that a function supplies at each call, where values returns the bound values for the arguments of a call.
func operations(opened func() *store.Store, tables []string, statement string, results rlr.Decoder[[]any], values func(args []any) ([]any, error)) []rlr.Method {
	limit, size := deadline(), batch()
	bind := func(args []any) ([]any, error) {
		computed, err := values(args)
		if err != nil {
			return nil, err
		}
		bound := make([]any, len(computed))
		for i, v := range computed {
			text, err := rlr.JSON(v)
			if err != nil {
				return nil, unavailable(err)
			}
			bound[i] = string(text)
		}
		return bound, nil
	}
	fault := func(ctx context.Context, err error) error {
		switch {
		case strings.Contains(err.Error(), zeroDivisor):
			return failure(rlr.Rejected.TypeID())
		case ctx.Err() != nil:
			return failure(rlr.Cancelled.TypeID())
		}
		return unavailable(err)
	}
	decode := func(rows []string) ([]any, error) {
		out, err := rlr.Decode(rlr.Raw("["+strings.Join(rows, ",")+"]"), results)
		if err != nil {
			return nil, unavailable(err)
		}
		return out, nil
	}
	run := func(_ rlr.Invocation, args []any) ([]any, error) {
		bound, err := bind(args)
		if err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		defer cancel()
		rows, err := opened().Query(ctx, tables, store.State, statement, bound)
		if err != nil {
			return nil, fault(ctx, err)
		}
		return decode(rows)
	}
	open := &scans{open: map[int64]*scan{}}
	start := func(_ rlr.Invocation, args []any) ([]any, error) {
		bound, err := bind(args)
		if err != nil {
			return nil, err
		}
		handle := open.add(&scan{bound: bound})
		time.AfterFunc(10*limit, func() { open.abandon(handle) })
		return []any{handle}, nil
	}
	fetch := func(c *scan, handle int64) ([]any, error) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.done {
			return decode(nil)
		}
		if !c.started {
			ctx, cancel := context.WithTimeout(context.Background(), limit)
			cursor, err := opened().Cursor(ctx, tables, store.State, statement, c.bound)
			if err != nil {
				defer cancel()
				return nil, fault(ctx, err)
			}
			c.started, c.cursor, c.ctx, c.cancel = true, cursor, ctx, cancel
			time.AfterFunc(limit, func() { open.expire(handle) })
		}
		rows, err := c.cursor.Next(size)
		if err != nil {
			return nil, fault(c.ctx, err)
		}
		if c.ctx.Err() != nil {
			return nil, failure(rlr.Cancelled.TypeID())
		}
		if c.cursor.Done() {
			c.cursor.Close()
			c.cancel()
			c.cursor, c.done = nil, true
		}
		return decode(rows)
	}
	next := func(_ rlr.Invocation, args []any) ([]any, error) {
		c := open.get(args[0])
		if c == nil {
			return nil, failure(rlr.Cancelled.TypeID())
		}
		handle, _ := args[0].(int64)
		rows, err := fetch(c, handle)
		if err != nil {
			open.end(handle)
			return nil, err
		}
		return rows, nil
	}
	end := func(_ rlr.Invocation, args []any) ([]any, error) {
		open.end(args[0])
		return nil, nil
	}
	return []rlr.Method{
		{Name: "run_", Private: true, Invoke: run},
		{Name: "open_", Private: true, Invoke: start},
		{Name: "next_", Private: true, Invoke: next},
		{Name: "close_", Private: true, Invoke: end},
	}
}

// failure returns a catalog error.
func failure(id rlr.ErrorTypeID) error { return rlr.NewError(id, nil) }

// unavailable reports a fault of the store on the diagnostic output and returns Unavailable!.
func unavailable(err error) error {
	os.Stderr.WriteString("ritchie runtime: the store failed: " + err.Error() + "\n")
	return failure(rlr.Unavailable.TypeID())
}
