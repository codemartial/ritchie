# Tour

The ten programs in this directory introduce the parts of Ritchie that
store state and react to events. Read them in order, because each program
uses what the earlier ones introduced.

Each program `NN-name.ri` has a file `NN-name.out` with what it prints.
Run a program on an empty store in memory with:

```sh
ritchie run --data= 01-entities.ri
```

Each section below states what the program does, shows its output, and
explains the lines that produce that output.

## 01-entities.ri: stored records

The program stocks pens, takes some, and tries to take more than there
are.

```text
created pen
take 50 rejected
7
no ink
```

- `$Item { ... }` declares an entity: a record that the program stores
  and finds again. `unique String sku` means that one `sku` identifies
  one item.
- Only the methods of `$Item` read and write its fields, as
  `self.stock`. Each call of a method is one transaction, which stores
  all of its changes or none of them.
- `$Item[sku: "pen"] else create $Item { ... }` finds the pen or creates
  it. The `then` block runs only when the pen was created, which prints
  `created pen`.
- `__invariants()` must hold after every transaction. `take(50)` would
  leave the stock at -43, so the call stores nothing and raises
  `Rejected!`. The `handle` arm prints `take 50 rejected`, and the stock
  stays at 7.
- `pen.id` is the identity of the pen, and `$Item[id]` finds the pen by
  it. A lookup that finds nothing, as for `"ink"`, raises `NotFound!`.

## 02-transfer.ri: one transaction, several records

The program moves money between three accounts, and one transfer fails
halfway.

```text
share refused
70
30
0
```

- `$Account.pay` takes a second account, `to`, and changes both balances
  in one transaction.
- `Short!` declares an error. `-> none | Short!` states that `pay`
  returns nothing or raises `Short!`, and `return Short!` raises it. A
  raised error cancels every change of the transaction.
- `ada.share([bob, cy], 40)` calls `pay` twice inside its own
  transaction. Ada has 70 after paying bob 30, so the payment to bob
  succeeds and the payment to cy raises `Short!`. The error cancels both
  payments, so bob keeps 30 and cy keeps 0.

## 03-values.ri: field types

The program stores an order and marks it paid.

```text
bob@example.com (web): OPEN
bob@example.com (web): PAID
```

- `Status { OPEN, PAID }` is an enum, and printing one prints the member,
  `OPEN`. `Channel { WEB: "web", ... }` gives each member a value, and
  printing one prints the value, `web`.
- `Email := String` declares a new type that is stored as a `String` and
  is kept apart from other strings.
- `unique UUId ref` keys the order by a UUID, which
  `UUId.fromString` makes from text.
- `Status status = Status.OPEN` gives the field a default, so `create`
  can leave it out.

## 04-streams.ri: events and reactors

The program places two orders and cancels one. Two reactors record what
happened.

```text
order 1: placed for 30.00
order 2: placed for 12.50
order 2: cancelled
placed in total: 42.50
```

- `Orders~> { ... }` declares a stream, a fixed list of event types.
  `Orders~>Placed { ... }` publishes an event.
- `$Order.place` does not use `self`, so it is called on the type, as
  `$Order.place(1, 30.00)`. It creates the order and publishes `Placed`
  in one transaction, so the order and its event are stored together.
- `@Shop {}` declares a service, and `@Shop.sum(Placed e) <~ Orders`
  declares a reactor: a service method that the runtime calls once for
  each event. `sum` takes only `Placed` events. `journal` has no event
  type, so it takes every event and chooses with `match`.
- The events of one order reach a reactor in the order they were
  published, so the log of order 2 exists when `cancelled` arrives.
  Events of different orders can arrive at the same time.
- Each reactor keeps its own position in the stream.
  `Orders~>.lag(@Shop.sum)` counts the events that `sum` has not
  finished, and `main` waits until both counts are 0 before it prints.
- A reactor finds a record by its identity or a unique field, so the one
  `$Sum` has the key `"all"`.

## 05-changes.ri: change streams

The program moves a task through three stages and prints each change.

```text
version 1: new
version 2: doing
version 3: done
```

- Every entity type has a change stream, `$Task~>`, with one event per
  stored change. No method publishes these events.
- The event carries the `version` of the change and the fields after the
  change in `state`.
- A run ends only after every reactor has finished its events, so `main`
  does not wait.

## 06-replay.ri: rejected events and replay

The program publishes a job that the worker can do and one that it
cannot, then replays both.

```text
ritchie runtime: the consumer Worker.run rejected the event at position 2 of Jobs with Unsupported!, and the event is in its quarantine
copies: 1
ritchie runtime: the consumer Worker.run rejected the event at position 2 of Jobs with Unsupported!, and the event is in its quarantine
copies: 2
```

- `main` publishes directly, because the module that declares a stream
  may publish to it.
- `@Worker.run` returns `Unsupported!` for the `shred` job. A reactor
  that returns an error rejects its event: the runtime reports it on
  standard error, sets the event aside, and goes on with the next one.
- `Jobs~>.rewind(@Worker.run)` moves the reactor back to the oldest
  event that the stream keeps, so it receives both jobs again. The copy
  runs a second time, and the shred job is rejected again.

## 07-messages.ri: calls and messages

The program calls a service method once and sends it a message once.

```text
audit: by call
sent
audit: by message
```

- `@Audit.record(...)` calls the method, and `@Audit->record(...)` sends
  it a message.
- `print` waits for every call made before it, so the call's line comes
  before `sent`.
- A message only queues the work, and the sender gets no result or
  error back. Its line comes after `sent`, and the run ends once the
  message is handled.

## 08-timers.ri: delayed and repeated events

The program sets two reminders and cancels one, and it starts a beat that
stops itself after three beats.

```text
reminder for task 1
beats: 3
```

- `after 50ms` delivers an event once the delay has passed, and
  `every 50ms` delivers it once per period.
- `#` before a field makes it the key of the event.
  `Timers~>Reminder.cancel(2)` withdraws the pending reminder with key 2,
  so only task 1 is reminded.
- The beat reactor cancels the beat on its third call. `main` waits
  three more periods, and the count stays at 3.

## 09-queries.ri: views and queries

The program stores three customers and three orders and prints five
reports.

```text
order 1: 150.00
order 3: 80.00
Asha 2 170.00
Dara 1 80.00
Emre 0 0
Asha 2 170.00
Emre has no order
Oslo
Pune
```

- `%OrderLine { from ... select ... }` declares a view: rows built from
  `$Order` with the columns that `select` lists.
- `%large(Decimal floor) -> %OrderLine` is a query that returns rows of
  the view, and `for l in %large(50.00)` loops over them. Orders 1 and 3
  are at least 50.00.
- `%revenue` and `%spenders` group orders by customer. `$Order? o`
  keeps a customer without orders, so Emre appears with 0. `%spenders`
  joins without `?`, which drops Emre, and `having revenue > floor`
  drops Dara.
- `not exists(...)` keeps a customer with no matching order, and
  `select distinct` prints Pune once.

## 10-http.ri: HTTP routes

The program registers two service methods as HTTP routes. Serve them
with:

```sh
ritchie run --data= --serve 10-http.ri
```

- `r::@Gateway.external(method: @Bank.deposit)` makes a method a route.
  `budget` limits the time of each request. The program serves only the
  methods it registers.
- A route is `POST /<module>/<Service>/<method>`. The module of a
  one-file program is its file name without `.ri`. The request body has
  one JSON member per parameter, and the response body is the result:

```sh
curl -X POST -H 'Content-Type: application/json' \
     -d '{"owner":"ada","amount":50}' \
     http://127.0.0.1:7824/10-http/Bank/deposit
```

- This request returns `50`. A withdrawal of 500 raises `Short!`, which
  returns status 422 with the fields of the error:

```json
{"type":"urn:ritchie:error:Short","title":"Short!","status":422,"detail":"Short! { balance: 50 }","ritchieFields":{"balance":50}}
```

- An unknown owner raises `NotFound!`, which returns status 404.
- A request with an `Idempotency-Key` header that is sent again returns
  the first reply and changes nothing.
