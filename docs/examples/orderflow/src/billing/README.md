# The billing module

`billing` charges the account of the customer of each reserved order and
publishes `Paid` or `PaymentFailed`.

- `$Account` holds the balance of one customer. `$Account.charge` takes
  the total and publishes `Paid`, or publishes `PaymentFailed` when the
  balance is too small, in one transaction.
- `@Billing.charge` reacts to `Reserved`. A lookup of a customer without
  an account raises `NotFound!`, and the `handle` arm publishes
  `PaymentFailed` for the order.
- `@Billing.open` creates the account on its first call and finds it on
  a later one.
- `@Billing.deposit` and `@Billing.balance` change and read one account.
  A deposit of zero or less raises `NotPositive!` and changes nothing. A
  deposit over HTTP that is sent again credits the account again.
