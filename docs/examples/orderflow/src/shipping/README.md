# The shipping module

`shipping` publishes `Shipped` for each paid order. It owns no entity,
because it decides nothing: every paid order ships.

- `@Shipping.ship` reacts to `Paid`. A consumer that runs again after a
  crash repeats its publication without adding a second `Shipped`.
