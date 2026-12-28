# The billing module

`billing` charges the account of the customer of each reserved order and
publishes `Paid` or `PaymentFailed`.

- `$Account` holds the balance of one customer. `$Account.take` subtracts
  the total of an order and adds the order to `taken` in one transaction,
  or returns `false` when the balance is too small. A repeated call finds
  the order in `taken` and changes nothing.
- `$Charge` stores the outcome of one order. `$Charge.decide` stores the
  first outcome and publishes `Paid` or `PaymentFailed` in one
  transaction. A later call publishes the stored outcome again.
- `@Billing.charge` reacts to `Reserved`. It takes money only while the
  charge is open. `$Account.settle` then removes the order from `taken`.
  A crash just before that call can leave the order in `taken`, which has
  no effect, because the charge has its outcome.
- `$Account.get(customer: ...)` returns `none` for a customer without an
  account, and `if a` selects the arm. Such a payment fails.
- `@Billing.open` creates the account on its first call and finds it on
  a later one.
- `@Billing.deposit` and `@Billing.balance` change and read one account.
  A deposit of zero or less raises `NotPositive!` and changes nothing. A
  deposit over HTTP that is sent again credits the account again.
