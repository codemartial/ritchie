# The shipping module

`shipping` publishes `Shipped` for each paid order. It owns no entity,
because it decides nothing: every paid order ships.

- `@Shipping.ship` reacts to `Paid`. When an interrupted order starts
  again, a second `Paid` can publish a second `Shipped`. `fulfilment`
  accepts it, because recording the state again changes nothing.
