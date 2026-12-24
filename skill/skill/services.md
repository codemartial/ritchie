Read this file when a program serves its methods over HTTP, calls services concurrently, or handles remote failures.

# Services in depth

This file extends the core sections "Services", "Remote failures", and
"Futures".

## A served program

```ritchie
UnknownItem! { String item }

Line {
    String item
    Int qty
}

Line.text() -> String { return f"{self.qty} x {self.item}" }

@Pantry {}

@Pantry.total(String[] items, Int[] qtys) -> Int | UnknownItem! {
    Int sum = 0
    for i in range(count(items)) {
        if items[i] != "pear" { return UnknownItem! { item: items[i] } }
        sum += 5 * qtys[i]
    }
    return sum
}

@Pantry.lines(Line[] lines, Int16 limit = 10) -> String[] {
    String[] out = []
    for l in lines { out = append(out, l.text()) }
    return out
}

@Pantry.price(Decimal unit, Int[3] qtys, Date day) -> Decimal {
    return unit * Decimal.fromInt(qtys[0] + qtys[1] + qtys[2])
}

main() {
    print(@Pantry.total(["pear"], [2]))         // 10
}
```

`rcrun --serve pantry.ri` prints `10`, then serves each service method at
`POST http://127.0.0.1:7824/{module}/{Service}/{method}`, here
`/pantry/Pantry/total`. `--serve=8080` selects another port. The module of a
one-file program is its file name without `.ri`. Requests run concurrently.

A request has `Content-Type: application/json` and a JSON object with one
property per parameter. A parameter with a default may be left out.

| Type | JSON form |
|---|---|
| struct | an object of its fields |
| enum | its member name, as in `"GREEN"` |
| dictionary | an array of `{"key": ..., "value": ...}` objects |
| `Decimal` | a number or a string in a request, a string that keeps its scale in a response |
| `Date`, `Time` | a string, as in `"2026-03-02"` and `"23:30:00"` |
| `Duration` | seconds followed by `s`, as in `"90.5s"`. `"200ms"` gets 400 |

These are requests to `/pantry/Pantry/{method}`:

| Method | Body | Status | Response |
|---|---|---|---|
| `total` | `{"items": ["pear", "pear"], "qtys": [2, 1]}` | 200 | `15` |
| `total` | `{"items": ["kiwi"], "qtys": [1]}` | 422 | `UnknownItem!` problem, `"ritchieFields":{"item":"kiwi"}` |
| `total` | `{"items": ["pear"]}` | 400 | `Malformed!: missing property "qtys"` |
| `lines` | `{"lines": [{"item": "fig", "qty": 2}]}` | 200 | `["2 x fig"]` |
| `lines` | `{"lines": [], "limit": 40000}` | 400 | `Malformed!: 40000 is outside the range of the integer type` |
| `price` | `{"unit": "1.50", "qtys": [1, 2, 3], "day": "2026-03-02"}` | 200 | `"9.00"` |

- A declared error, `OutOfRange!`, or `DivisionByZero!` that leaves the method
  returns 422 with `Content-Type: application/problem+json`. The body has
  `type`, `title`, `status`, `detail`, and `ritchieFields`, which holds the
  error's fields.
- The `detail` of a `Malformed!` body identifies the property or value that
  failed.
- A method without a result returns 204, and a path that matches no method
  returns 404. `http.md` lists the other statuses.

## Remote failures

To test a handler, a service can return a built-in error, such as
`Unavailable!`, only under `rcc --debug` or `rcrun --debug`. The handler code is
the same without `--debug`.

```ritchie
@Weather {}

@Weather.reading(String station, Duration d) -> Int {
    if station == "north" { return Unavailable! }
    r::Clock.sleep(d)
    return 3
}

main() {
    Int a = @Weather.reading("north", 0ms) handle Unavailable! => -1
    Int c = @Weather.reading("west", 2500ms) handle Cancelled! => -2
    print(f"{a} {c}")                           // -1 -2
}
```

The second call exceeds the default limit of 2000 ms, so the runtime fails it
with `Cancelled!`. `RITCHIE_ENTRY_BUDGET_MS=300` shortens the limit, also for
served requests, which makes a timeout test fast.

## Futures and cancellation

- A use of a result waits for its call and for every call sent before it. Of
  two failed calls, the program sees the one sent first.
- A call waits for the earlier ones, and does not overlap them, when it takes
  the result of one, or when a use of a result, such as an `if`, or an entity
  call stands between them.
- To overlap a read of an entity with other calls, put it in a service method
  that only reads.
- A loop sends the reading calls of all its iterations before a `break`, so
  they may all run although the loop uses only some results.

## Standard error

`RITCHIE_LOG_LEVEL=2` writes, besides `log` output, each error that leaves a
service method, handled or not, with its `at` and `raised by` lines, which show
the method behind a failing HTTP test. Level 0 writes nothing, and level 1 is
the default.
