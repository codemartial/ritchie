# Order flow

## Problem

A shop sells items at fixed prices and holds each in limited stock. When a
customer orders an item, the shop reserves the stock, charges the account
of the customer, and ships the order. An order fails when the shop holds
too little stock or the customer has no account or too little money in it,
and the stock of an order whose payment failed returns to the shelf. The
shop reports at any time the state of each order, how many orders are in
each state, and how much each customer spent on shipped orders.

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
| `orders` | `$Product`, `$Order`, and the view `%OrderLine` |
| `inventory` | `$Stock` and `$Reservation` |
| `billing` | `$Account` and `$Charge` |
| `shipping` | no entity |
| `fulfilment` | `$Progress` |
| `app` | `main` and the HTTP routes |

- **Each decision commits with its event.** `$Order.place`,
  `$Reservation.decide`, and `$Charge.decide` each store a decision and
  publish it in one transaction, so a crash leaves either both or
  neither.
- **An interrupted order starts again.** The runtime executes a consumer
  once for each event. An event whose consumer is executing when the
  process ends goes to the quarantine of that consumer, so its order
  stops. `main` therefore first calls `@Fulfilment.recover`, which
  publishes `Placed` again for each order without a final state.
- **Each step can be repeated.** `$Reservation` and `$Charge` store the
  decision about one order, and a repeated event publishes the same
  decision again. A crash can also fall between the change of a stock or
  a balance and the decision, so `$Stock` and `$Account` store the orders
  that they have changed. An order therefore reserves stock and pays at
  most once.
- **One module holds the policy.** `fulfilment` alone decides that a
  failed payment releases stock and which orders start again. Its
  consumers of the four streams run independently, so `Shipped` can
  arrive before `Paid`, and `$Progress.advance` keeps the later state.
- **Reports are queries.** A module reads the entities of another module
  only through a view that the owner shares, such as `%OrderLine`. A
  report reflects the events that `fulfilment` has consumed so far.
- **Routes are registered in `main`.** Under `--serve` the program accepts
  orders, deposits, and queries over HTTP. An order that is sent again
  changes nothing, and a different order with the same number is refused.
  A deposit that is sent again executes again.

## Running

```sh
ritchie run orderflow.ritchie.toml          # prints expected.out
ritchie run orderflow.ritchie.toml          # a second run prints expected.out2
sh drive.sh                                 # prints expected.http
```

`main` places six orders. Order 4 has no quantity and is refused. Order 1
ships, order 2 finds too little stock, and order 3 costs more than the
balance of bob, so its stock returns. Order 5 fails its payment because
cy has no account, and order 6 ships. A different order with the number 6
is refused. A second run on the stored state places nothing new and
prints the same lines.

`drive.sh` starts the program with `--serve`, sends deposits and orders,
and prints one line per request. `RITCHIE` gives the command when it is
not on the path, and `PORT` a port other than 7824.
