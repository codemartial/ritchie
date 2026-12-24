# The inventory module

`inventory` reserves stock for each placed order, publishes `Reserved` or
`OutOfStock`, and returns the stock of an order whose payment failed.

- `Reserved` carries the customer and the total of the order, which
  `billing` needs to charge it.
- `$Stock` holds the quantity of one item. `$Stock.reserve` uses `self`,
  so it is called on one stock, and each call is one transaction. Its
  parameter is a `Placed` event of another module, written in full as
  `orders::Orders~>Placed`. The quantity falls in the same commit that
  publishes `Reserved`. Too little stock publishes `OutOfStock` and
  changes nothing.
- `restock` and `quantity` change and return the quantity. Other code
  reaches a field only through such methods.
- `$Reservation` records the item and quantity of an order, so `release`
  can find them from the order number, which is all `PaymentFailed`
  carries.
- `$Stock[item: item] else create $Stock {...}` returns the stock of an
  item or creates it, in one step. `@Inventory.stock` therefore sets a
  quantity only on its first call, and a second run of `main` keeps the
  shelf.
- `@Inventory.reserve(Placed e) <~ orders::Orders` is a consumer: the
  runtime calls it once for each `Placed`. After `<~` the stream is
  already given, so the event needs no stream prefix. An unknown item
  raises `NotFound!`, and the `handle` arm publishes `OutOfStock`. The
  reservation is created before `s.reserve(e)`, so every order that
  reaches `Reserved` has one when `release` looks for it.
- `@Inventory.release` returns the reserved quantity to the shelf, and
  `@Inventory.available` reads it.
