Process stock withdrawals in a helper function.

- Define an enumeration `Status` with the values OK, LOW, and EMPTY, and a function `status(n)` returning EMPTY for 0, LOW below 3, and OK otherwise.
- Define two failure types: `Missing` carrying the item name, and `Overdraw` carrying the item name, the wanted quantity, and the quantity on hand. Signal them the way the language does for typed, recoverable failures and recover from them in the caller.
- Write `take(stock, name, qty)`, where stock maps item names to integer counts, which fails with `Missing` for an unknown name, fails with `Overdraw` when `qty` exceeds the count, and otherwise yields the stock with `qty` removed.
- Write `run(stock, names, qtys)`, which applies each withdrawal in order with `take`, recovering from each failure so that a failed line i (counting from 0) leaves the stock unchanged and outputs `line i: no NAME` or `line i: NAME wants WANT, has HAVE`. `run` produces these lines itself and yields them together with the final stock, and `solve` places them in the output text ahead of the stock lines.
- In `solve`, with stock nail 5 and screw 4, call `run` with the withdrawals nail 2, glue 1, screw 9, nail 3, screw 2, then output `NAME COUNT STATUS` for each item in ascending name order, where STATUS is the status value's name in upper case.
