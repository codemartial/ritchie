# The wallet module

Every `.ri` file of this directory belongs to the module `wallet`. Read
the files in the order below, which is the order of their dependencies.

## `wallet.ri`

The file declares the members, the wallet, and the three streams, and it
holds every rule that changes a balance or a fee.

- `Owner := String` is a distinct type. An `Owner` is stored as text, and
  the compiler keeps it apart from other `String` values.
- `Tier { BASIC, GOLD }` is an enum. `Tier.fee()` is a method of the enum,
  and an enum with a method can be a parameter of a service method, as
  `@Bank.open` requires. `c ? a : b` selects one of two values.
- `PERIODS` is a module constant, and `Short!` is an error type whose
  fields describe a refused payment. `NotPositive!` refuses an amount of
  zero or less, which would otherwise move money in the wrong direction.
- `$Wallet` is an entity: a stored record with an identity. `unique`
  makes the owner identify one wallet, and `= 0.00` gives a field a
  default. Only the methods of the wallet read and write its fields, and
  each method call is one transaction.
- `__invariants()` is checked before each commit, and a commit that would
  leave a negative balance stores nothing and raises `Rejected!`.
- `Ledger~> { ... }` declares a stream as a closed list of events.
  `$Wallet#` is the type of the identity of a wallet, and an event with
  one field of an identity type has that field as its ordering key. A
  consumer receives the events of one key one at a time and in the order
  of their commits. `Paid` has no identity field, and an event that an
  entity method publishes without a key has the identity of the
  publishing wallet as its key.
- `$Wallet.open` does not use `self`, so it is called on the type, as
  `$Wallet.open(owner, tier)`. It creates the wallet and publishes its
  first events, and one transaction stores all of them. A second wallet
  with the same owner cannot be created, so a second call raises
  `Duplicate!` and stores nothing.
- `Ledger~>Opened { ... }` in a method publishes an event, which commits
  with the changes of the method. `every 100ms` makes the stream accept
  `Due` once per period, and `Fees~>Due.cancel(self.id)` withdraws the
  pending `Due` of that key.
- `$Wallet.pay` takes the payee as a parameter of the same entity type,
  which makes it a participant of the transaction, and the call
  `to.credit(amount)` joins that transaction. A returned `Short!` discards
  every change and publication of the call. A line break inside
  parentheses continues a statement, which keeps each line short.
- `$Wallet.accrue` returns early once the wallet has accrued every
  period, because a `Due` that the stream accepted before the
  cancellation committed is still delivered.

## `reactions.ri`

The file holds the consumers of the streams and the records that they
write. Each consumer follows the commit that it reacts to and is not part
of that commit.

- `$Statement` is keyed by the identity of its wallet, which every ledger
  event carries. Its methods `credit` and `debit` take a ledger event as
  their parameter, written with its stream as `Ledger~>Credited`.
- `@Statements {}` declares a service. `@Statements.post(e) <~ Ledger` is
  a consumer, a service method that the runtime calls once for each event
  of the stream. Its parameter has no type, so it receives every event,
  and `match e` selects the arm of the event. An arm names the event
  without its stream, as `case Opened o`. The compiler requires an arm
  for every event of the stream or an `any` arm.
- `create $Statement { ... }` stores a new instance, and
  `$Statement[wallet: c.wallet]` looks an instance up by a unique field.
  The runtime executes a consumer once for each event, so no line is
  added twice.
- `@Receipts.record(Paid p) <~ Payments` receives only `Paid`.
  `@Mail->tell(...)` sends a message: the consumer continues when the
  message is queued on the channel of `@Mail`, and it receives no
  result. Each
  note is a `$Note` of its own, which `@Mail.tell` creates.
- `$Wallet~>` is the change stream of the wallet, with one event per
  committed change. Its event has the identity of the wallet in `id` and
  the version of the commit in `version`.
- `$Audit[wallet: e.id] else create $Audit {}` returns the audit of the
  wallet or creates it in one atomic step. The parentheses around it
  allow the line break.
- `$Wallet[d.wallet]` looks a wallet up by its identity.

## `bank.ri`

`@Bank` is the interface of the program to its members, and `main.ri`
serves four of its methods over HTTP.

- `@Bank.open` calls `$Wallet.open`, and its `handle` arm receives the
  `Duplicate!` of a second opening and returns, so the second opening
  changes nothing.
- `-> Decimal | Short! | NotPositive!` lists the errors that the method
  can raise. A lookup of an unknown owner raises `NotFound!`, which HTTP returns with
  status 404.

## `report.ri`

The file holds the queries. A query reads the stored entities at one
snapshot and returns rows of a projection.

- `%Name { Owner owner }` declares a projection, and `%members()` returns
  its rows from `from`, `select`, and `sort` clauses. `%Note`,
  `%Wallet`, and `%Receipt` are the implicit projections of the
  entities, with every field.
- `%paid` groups the receipts by payer and sums their amounts.
  `not exists(...)` keeps a wallet without a receipt as payer, and
  `select distinct` keeps one row per payee.

## `main.ri`

- `play` is the scenario of the first run. `handle` after a statement
  receives the errors of that statement, and the arm prints the `Short!`
  value of the refused payment.
- The consumers and the messages work after the calls of `play` return,
  so `main` waits until `settled` holds before it prints. `lag` counts
  the events that a consumer has not settled, and a query call outside a
  `for` loop returns its rows as an array, which `count` measures. The
  notes are complete when there is one note for each receipt.
- `for not settled() { ... }` repeats its body while the condition holds,
  and `r::Clock.sleep` suspends `main` between two checks.
- `r::@Gateway.external` registers a service method as an HTTP route,
  which `ritchie run --serve` serves.
- A second run finds the wallets of the first run through `%members`,
  skips `play`, and prints the same state.
