# The fulfilment module

`fulfilment` records the state of each order from the streams of the
four other modules, answers the reports, and holds the two policies of the
process: a failed payment releases the reserved stock, and an interrupted
order starts again.

- `State { ... }` is an enum. `State.rank` orders its members with a
  `match` on `self`: the three states in progress rank 1 to 3, and `any`
  gives the three final states rank 4. They can share a rank because an
  order reaches only one of them. `FINAL` lists them, and `State.final` is
  the test that `main` calls.
- `$Progress` holds the state of one order. Each stream has its own
  consumer and the consumers run independently, so `Shipped` can arrive
  before `Paid`. `$Progress.advance` therefore keeps the state of higher
  rank.
- `%Progress.inState` is a query on `%Progress`, the view that every
  entity has with one column per field.
- `%StateCount` is a view that lists its columns and has no source.
  `%byState` fills it with `group by` and `count`.
- `%revenue` joins `orders::%OrderLine` with `$Progress` on the order
  number and sums the totals of the shipped orders of each customer.
- `%unfinished` returns the orders that have no progress in a final state.
  `not exists` also keeps an order without any progress.
  `@Fulfilment.recover` calls `orders::@Orders.resend` for each of them.
  An order whose events are still waiting for delivery gets a second
  `Placed`, which has no effect, because every step can be repeated.
- `record` is the routine that every consumer calls. It finds or creates
  the progress of an order and advances it.
- Each consumer records one state. `@Fulfilment.unpaid` releases the stock
  before it records `REJECTED_PAYMENT`, so a reader that sees the final
  state also sees the stock back on the shelf. In the same way,
  `@Fulfilment.shipped` calls `inventory::@Inventory.ship` first.
- `@Fulfilment.state` raises `NotFound!` for an order that `fulfilment`
  has not recorded yet. `summary` and `revenue` return the rows of a
  query, which HTTP returns as an array of objects.
