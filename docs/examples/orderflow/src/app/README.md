# The app module

`app` holds `main`, which registers the HTTP routes and runs a scenario
of six orders.

- `routes` registers eight service methods with
  `r::@Gateway.external`. Under `--serve` each is served at
  `POST /<module>/<Service>/<method>`, and no other method is.
- `main` first calls `@Fulfilment.recover`, which starts again each order
  that the end of the last process interrupted.
- `settle` waits until an order is final and returns its state.
  `r::Clock.sleep` pauses between two reads. The `handle` after the loop
  covers its body, and `continue` starts the next pass while
  `fulfilment` has not recorded the order.
- `main` sets the price and stock of two items and opens three accounts
  through calls that create on the first run and find on a later one, so a
  second run changes nothing.
- The `handle` on order 4 prints the field of the `orders::Invalid!`
  that it raises, and the one on the second order 6 prints that of
  `orders::NumberTaken!`.
- `main` then prints the final state of each order, the stock of each
  item, the balance of each customer, and the two reports.
