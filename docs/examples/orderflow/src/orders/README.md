# The orders module

`orders` validates and stores each order and publishes `Placed`. It reads
no other module.

- `Orders~> { ... }` declares a stream as a closed list of events. Only
  `orders` publishes `Placed`, and any module can consume it.
- `Invalid! { Int order }` is an error type with one field.
- `$Order` is an entity: a stored record whose fields only its own
  methods read and write. `unique Int number` lets one number identify
  one order.
- `$Order.place` does not use `self`, so it is called on the type, as
  `$Order.place(...)`. It creates the order and publishes `Placed`, and
  one transaction stores both. A second order with the same number cannot
  be created, so a repeated call raises `Duplicate!` and stores nothing.
- `%OrderLine` is a view of `$Order`, with the columns that `select`
  lists. Other modules query the view and cannot read `$Order`, so the
  view decides which fields leave the module.
- `@Orders {}` declares a service, and `@Orders.place` is the method that
  HTTP calls. Its parameters are the members of the JSON request.
  `-> none | Invalid!` states that it returns no value and can raise
  `Invalid!`. Its `handle` arm receives the `Duplicate!` of a repeated
  number and returns, so the first placement stands.
