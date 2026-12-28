# The inventory module

`inventory` reserves stock for each placed order, publishes `Reserved` or
`OutOfStock`, and returns the stock of an order whose payment failed.

- `Reserved` carries the customer and the total of the order, which
  `billing` needs to charge it.
- `$Stock` holds the quantity of one item on the shelf. Its dictionary
  `held` has the quantity of each order in progress. `$Stock.hold` takes
  the quantity from the shelf and adds the order to `held` in one
  transaction. A repeated call finds the order in `held` and changes
  nothing.
- `$Stock.release` returns the quantity of an order to the shelf, and
  `$Stock.ship` only removes the order from `held`. Both change nothing
  when the order is not in `held`, so they can be repeated.
- `$Reservation` stores the decision about one order and its item.
  `$Reservation.decide` stores the first decision and publishes it in one
  transaction. A later call publishes the stored decision again. Its
  parameter is a `Placed` event of another module, written in full as
  `orders::Orders~>Placed`.
- `$Stock[item: item] else create $Stock {...}` returns the stock of an
  item or creates it, in one step. `@Inventory.stock` therefore sets a
  quantity only on its first call, and a second run of `main` keeps the
  shelf.
- `@Inventory.reserve(Placed e) <~ orders::Orders` is a consumer: the
  runtime calls it once for each `Placed`. After `<~` the stream is
  already given, so the event needs no stream prefix. It holds stock only
  while the reservation is open. An item without stock raises
  `NotFound!`, and the `handle` arm gives `false`, which refuses the
  order.
- `@Inventory.release` and `@Inventory.ship` find the item of an order in
  its reservation. `fulfilment` calls the first after a failed payment
  and the second after the shipment. `@Inventory.available` reads the
  quantity on the shelf.
