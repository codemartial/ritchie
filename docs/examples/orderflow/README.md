# Order flow

## Problem

A shop sells items that it holds in limited stock. When a customer orders
an item, the shop reserves the stock, charges the account of the customer,
and ships the order. An order fails when the shop holds too little stock
or the customer has no account or too little money in it, and the stock
of an order whose payment failed returns to the shelf. The shop reports at
any time the state of each order, how many orders are in each state, and
how much each customer spent on shipped orders.

Each step of an order changes state that another part of the shop owns, so
no single transaction covers a whole order. The design question is how the
steps pass an order from one to the next so that every order reaches
exactly one final state, stock and money balance, and a restart at any
point loses no order and charges no order twice.

## System design

The program has six modules in `src/`: one for each step of an order, and
`app` with `main`. The `README.md` of each module explains its code. Read
them in the order of the table, which is the order of their dependencies.
Each module owns its entities, publishes its decisions on a stream of its
own, and reacts to the streams of the modules before it.

An order passes through the modules in this order:

1. `orders` stores the order and publishes `Placed`.
2. `inventory` reserves the stock and publishes `Reserved`, or publishes
   `OutOfStock`.
3. `billing` charges the account and publishes `Paid`, or publishes
   `PaymentFailed`.
4. `shipping` publishes `Shipped` for each paid order.

`fulfilment` consumes every one of these events to record the state of
the order, and on `PaymentFailed` it calls `inventory` to return the
stock.

| Module | Owns |
|---|---|
| `orders` | `$Order` and the view `%OrderLine` |
| `inventory` | `$Stock` and `$Reservation` |
| `billing` | `$Account` |
| `shipping` | no entity |
| `fulfilment` | `$Progress` |
| `app` | `main` and the HTTP routes |

- **Each decision commits with its event.** `$Order.place`,
  `$Stock.reserve`, and `$Account.charge` each change their entity and
  publish the outcome in one transaction, so a crash leaves either both
  or neither.
- **A repeated reaction changes nothing.** A reactor that runs again
  after a crash receives the stored result of each call that it made
  before, and a publication that it repeats adds no event. Each order
  therefore reserves stock, charges an account, and ships at most once,
  and no module keeps a list of the orders it has handled.
- **One module holds the policy.** `fulfilment` alone decides that a
  failed payment releases stock. Its consumers of the four streams run
  independently, so `Shipped` can arrive before `Paid`, and
  `$Progress.advance` keeps the later state.
- **Reports are queries.** A module reads the entities of another module
  only through a view that the owner shares, such as `%OrderLine`. A
  report reflects the events that `fulfilment` has consumed so far.
- **Routes are registered in `main`.** Under `--serve` the program accepts
  orders, deposits, and queries over HTTP. A request that carries an
  `Idempotency-Key` header and is sent again receives the first reply.

## Running

```sh
ritchie run orderflow.ritchie.toml          # prints expected.out
ritchie run orderflow.ritchie.toml          # a second run prints expected.out2
sh drive.sh                                 # prints expected.http
```

`main` places six orders. Order 4 has no quantity and is refused. Order 1
ships, order 2 finds too little stock, and order 3 costs more than the
balance of bob, so its stock returns. Order 5 fails its payment because
cy has no account, and order 6 ships. A second run on the stored state places nothing new and prints the same
lines.

`drive.sh` starts the program with `--serve`, sends deposits and orders,
including requests repeated with one idempotency key, and prints one line
per request. `RITCHIE` gives the command when it is not on the path, and
`PORT` a port other than 7824.
