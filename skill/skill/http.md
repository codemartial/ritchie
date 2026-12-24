Read this file when a program with entities serves its operations over HTTP or maps failures to statuses.

# HTTP gateway

`services.md` describes requests and JSON forms, and `entities.md` describes
stored instances.

```ritchie
Short! { Int level }

$Jar {
    unique String label
    Int level = 0
}

$Jar.__invariants() -> Bool { return self.level <= 100 }

$Jar.fill(Int amount) -> Int {
    self.level += amount
    return self.level
}

$Jar.spill(Int amount) -> Int | Short! {
    if amount > self.level { return Short! { level: self.level } }
    self.level -= amount
    return self.level
}

$Jar.lock() { self.freeze() }

@Shelf {}

@Shelf.fill(String label, Int amount) -> Int {
    $Jar j = $Jar[label: label] else create $Jar {}
    return j.fill(amount)
}

@Shelf.spill(String label, Int amount) -> Int | Short! {
    return $Jar[label: label].spill(amount)
}

@Shelf.make(String label) { create $Jar { label: label } }

@Shelf.lock(String label) { $Jar[label: label].lock() }

@Shelf.slowFill(String label, Int ms) -> Int {
    r::Clock.sleep(ms * 1ms)
    $Jar j = $Jar[label: label] else create $Jar {}
    return j.fill(1)
}

main() {
    print(@Shelf.fill("a", 5))                  // 5
}
```

`rcrun --serve --data=shelf.db shelf.ri` serves the methods at
`http://127.0.0.1:7824/shelf/Shelf/{method}` and keeps the instances in
`shelf.db`. These requests run in order on a new database file, after `main`
has set `level` of the `$Jar` with label `a` to 5:

| Request | Status | Response |
|---|---|---|
| `fill` `{"label":"a","amount":45}` | 200 | `50` |
| `fill` `{"label":"a","amount":500}` | 500 | `Rejected!`, because the invariant fails |
| `spill` `{"label":"a","amount":500}` | 422 | `Short!` with `"ritchieFields":{"level":50}` |
| `spill` `{"label":"zz","amount":1}` | 404 | `NotFound!` |
| `make` `{"label":"b"}` | 204 | no body |
| `make` `{"label":"b"}` again | 409 | `Duplicate!` |
| `lock` `{"label":"b"}`, then `fill` `{"label":"b","amount":1}` | 204, 409 | `Frozen!` |
| `slowFill` `{"label":"c","ms":2500}` | 504 | `Unmodified!`, because the time ran out before the write |

## Statuses

| Status | Cause |
|---|---|
| 200, 204 | a result, no result |
| 400 | `Malformed!`, a body that does not match the parameters |
| 404 | `NotFound!`, a path that names no served method |
| 405 | a method other than `POST` |
| 409 | `Duplicate!`, `Conflict!`, `Frozen!` |
| 422 | a declared error, `OutOfRange!`, `DivisionByZero!` |
| 500 | `Rejected!`, `Unverified!` |
| 503 | `Unavailable!` |
| 504 | `Cancelled!`, `Unmodified!` |

- A consumer is not a route, so a request to it gets 404.
- `RITCHIE_ENTRY_BUDGET_MS` limits the time of a request, 2000 ms by default. A
  request that runs out of time returns 504 if it changed nothing, and a client
  can repeat it. It returns 500 with `Unverified!` if a write may be stored, and
  a client repeats only an idempotent request.

## Choosing the routes

```ritchie
@Shelf {}

@Shelf.wait(Int ms) -> Int {
    r::Clock.sleep(ms * 1ms)
    return ms
}

@Shelf.peek() -> Int { return 0 }

main() {
    r::@Gateway.external(method: @Shelf.wait, budget: 3000ms)
}
```

Without a registration, a program serves every service method. With one, it
serves only the registered methods, so `peek` gets 404, and `wait` with
`{"ms": 2500}` returns 200 because its limit is 3000 ms. The `budget` argument
is optional.
