# The orders module

`orders` holds the price of each item, validates and stores each order,
and publishes `Placed`. It reads no other module.

- `Orders~> { ... }` declares a stream as a closed list of events. Only
  `orders` publishes `Placed`, and any module can consume it.
- `Invalid! { Int order }` is an error type with one field.
- `$Product` holds the price of one item. `@Orders.offer` sets it on its
  first call. `@Orders.place` multiplies it by the quantity, so the
  customer does not state a price, and the order keeps its total when a
  price changes later.
- `$Order` is an entity: a stored record whose fields only its own
  methods read and write. `unique Int number` lets one number identify
  one order.
- `$Order.place` does not use `self`, so it is called on the type, as
  `$Order.place(...)`. It creates the order and publishes `Placed`, and
  one transaction stores both. A second order with the same number cannot
  be created, so the call raises `Duplicate!` and stores nothing.
- `$Order.announce` publishes `Placed` from the stored order. `place`
  calls it for a new order, and `@Orders.resend` for an order that
  `fulfilment` starts again.
- `%OrderLine` is a view of `$Order`, with the columns that `select`
  lists. Other modules query the view and cannot read `$Order`, so the
  view decides which fields leave the module.
- `@Orders {}` declares a service, and `@Orders.place` is the method that
  HTTP calls. Its parameters are the members of the JSON request.
  `-> none | Invalid! | ...` states that it returns no value and lists the
  errors that it can raise. Its `handle` arm receives `Duplicate!` and
  compares the stored order with the request. An equal order is a request
  that was sent again, and the method returns. A different order raises
  `NumberTaken!`.
