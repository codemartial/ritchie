Read this file when a program stores records that outlive one call, with `$Type` entities, unique keys, and transactions.

# Entities

## Instances

```ritchie
Low! {
    Int stock
    Int wanted
}

Level {
    Int stock
    Bool low
}

isLow(Int n) -> Bool { return n < 5 }

$Item {
    unique String sku
    Int stock = 0
}

$Item.__invariants() -> Bool { return self.stock >= 0 }

$Item.receive(Int n) -> Int {
    self.stock += n
    return self.stock
}

$Item.take(Int n) -> Int | Low! {
    if n > self.stock { return Low! { stock: self.stock, wanted: n } }
    self.stock -= n
    return self.stock
}

$Item.stock() -> Int { return self.stock }
$Item.level() -> Level { return Level { stock: self.stock, low: isLow(self.stock) } }
$Item.lock() { self.freeze() }

main() {
    $Item pen = $Item[sku: "pen"] else create $Item {} then {
        print("created")
    }
    print(pen.receive(10))                      // 10
    pen.take(50) handle {
        Low! e => print(f"{e.stock} in stock, {e.wanted} wanted")
    }
    $Item# id = pen.id
    print($Item[id].take(3))                    // 7
    print($Item[sku: "pen"] == pen)             // true
    print(pen.level())                          // Level { stock: 7, low: false }
    print(has($Item, sku: "ink"))               // false
    $Item? ink = $Item.get(sku: "ink")          // none
    print(ink == none ? 0 : ink.stock())        // 0
    $Item[sku: "cap"] else create $Item {}      // a statement: nothing reads it
    create $Item { sku: "pen" } handle Duplicate! => print("taken")
    pen.lock()
    pen.receive(1) handle Frozen! => print("frozen")
}
```

**Declaration and references**

- `$Item { ... }` declares a stored type. In a body, `$Item` is a reference to
  an instance, and references to one instance are equal.
- `pen.id` returns the identifier, of type `$Item#`, for the lookup `$Item[id]`.
- A query lists the instances of a type, as in
  `%all() -> %Item { from $Item i }` (`queries.md`).

**Lookup and creation**

- `create $Item { ... }` returns a reference, or raises `Duplicate!` when the
  unique key exists.
- `$Item[sku: "pen"] else create $Item {}` gets or creates an instance. The
  lookup sets the unique field, so the braces leave it out. A `then` block runs
  only on creation, and a get-or-create with `then` cannot be assigned to an
  existing variable.
- Of several concurrent get-or-create calls, one creates the instance and the
  others find it.
- An unread reference variable gets `variable.unread`, so write a get-or-create
  whose reference is not needed as a statement.
- Lookups follow the dictionary forms: `$Item[key]` raises `NotFound!` when no
  instance matches, `$Item.get(key)` returns `$Item?`, and `has($Item, key)`
  returns a `Bool`. The key is `sku: value` or an identifier. When only existence
  matters, use `has`, because the other two also fetch the state of the instance.

**Fields and methods**

- Only the entity's own methods use its fields, as `self.field`. Elsewhere
  `pen.stock` gets `module.unpublished-member`, so write a method for each field
  that other code reads. It may share the field's name.
- A method may call free functions and return a struct.
- A method whose body does not use `self` is type-level, so a call on an
  instance gets `call.receiver-kind`.
- `self.freeze()` makes later changes raise `Frozen!`.
- `self.archive()` deletes the instance, so a later lookup or call raises
  `NotFound!`.

## Transactions

A method call is one transaction. Its field changes and the events it
publishes commit together, and a method that returns an error stores nothing.
`__invariants()` runs before each commit. When two calls change one instance
at the same time, the runtime executes one of them again on the committed
state, so no update is lost.

```ritchie
Short! { Int level }

$Jar {
    unique String label
    Int level = 0
}

$Jar.pour($Jar to, Int amount) -> none | Short! {
    if amount > self.level { return Short! { level: self.level } }
    self.level -= amount
    to.level += amount
}

$Jar.share($Jar[] others, Int each) {
    for o in others { o.level += each }
    self.level -= each * count(others)
}

$Jar.level() -> Int { return self.level }

main() {
    $Jar a = $Jar[label: "a"] else create $Jar { level: 100 }
    $Jar b = $Jar[label: "b"] else create $Jar {}
    $Jar c = $Jar[label: "c"] else create $Jar {}
    a.pour(b, 30)
    a.pour(b, 500) handle { Short! e => print(f"a holds {e.level}") }
    a.share([b, c], 10)
    print(f"{a.level()} {b.level()} {c.level()}")    // 50 40 10
}
```

- One transaction changes instances of one entity type only: `self`, the `$T` and
  `$T[]` parameters, and those that the method looks up, creates, or reaches
  through a field of type `$T` or `$T?`. Use several instances only when they
  must change atomically.
- Pass an instance of another type as its identifier `$U#`, which the method can
  store and compare but not look up. Changing two types takes two method calls
  that commit separately (`design.md`).
- Because an entity method executes again after a conflict, it cannot run
  queries, call services, or read the clock or a random value. A service method
  passes such values as arguments.

## Field values

```ritchie
Status { OPEN, PAID }
Channel { WEB: "web", POST: "post" }

Status.settled() -> Bool { return self != Status.OPEN }

Email := String

Unknown! { String holder }

Email.host() -> String { return self }

$Account {
    unique Email holder
    Status status
    Channel channel
    UUId batch
}

$Account.pay() -> Status {
    self.status = Status.PAID
    return self.status
}

@Ledger {}

@Ledger.pay(String holder) -> Status | Unknown! {
    $Account a = $Account[holder: holder] handle NotFound! => return Unknown! { holder: holder }
    return a.pay()
}

main() {
    UUId batch = UUId.fromString("0193a1f0-0000-7000-8000-000000000001")
    create $Account { holder: "bo@example.com", status: Status.OPEN, channel: Channel.WEB, batch: batch }
    Status now = @Ledger.pay("bo@example.com")
    print(f"{now} {now.settled()} {Channel.WEB}")    // PAID true web
    @Ledger.pay("cy@example.com") handle Unknown! e => print(e.holder)
}
```

- Field types are the basic types, enums, distinct types, `Decimal`, the
  temporal types, structs, arrays, and identifiers `$T#`.
- A member of an enum with values prints its value.
- `Email := String` declares a distinct type. Inside its module, a `String`
  and an `Email` are interchangeable. Its methods read the value as `self`.
- `UUId` values come from `UUId.fromString(text)` and
  `r::Random.new().uuid()`.
- An entity refers to an instance of another type with an identifier field,
  such as `$Owner# ownerId`, and not a field of type `$Owner`. Set it with
  `create $Crate { ownerId: o.id }`, and join with `where c.ownerId == o.id`.
- `Decimal` has no conversion from text. Read an amount with two fraction
  digits as `Decimal.fromInt(Int.fromString(join(split(s, "."), ""))) * 0.01`,
  which gives `12.50` for `"12.50"`. An HTTP client sends a `Decimal` as a
  string.

## Other modules

```ritchie
// stock/stock.ri
$Item {
    unique String sku
    Int stock = 0
}

$Item.add(Int n) -> Int {
    self.stock += n
    return self.stock
}

@Depot {}

@Depot.open(String sku) -> $Item# {
    $Item i = $Item[sku: sku] else create $Item {}
    return i.id
}

@Depot.add($Item# id, Int n) -> Int { return $Item[id].add(n) }
```

```ritchie
// app/main.ri
$Hold {
    unique Int number
    stock::$Item# item
}

$Hold.item() -> stock::$Item# { return self.item }

main() {
    stock::$Item# id = stock::@Depot.open("pen")
    $Hold h = $Hold[number: 1] else create $Hold { item: id }
    print(stock::@Depot.add(h.item(), 3))      // 3
}
```

Another module can store, pass, and compare `stock::$Item#`. To read or change
the instance, it passes the identifier to a service of the owning module. In
another module, a field of type `stock::$Item`, a lookup `stock::$Item[id]`,
and a creation get `module.unpublished-member`.

## Runs and stored data

- `rcrun program.ri` keeps the entities in `program.db` in the working folder.
  `--data=PATH` selects another file, and `--data=` keeps them in memory for
  one run.
- With a kept file, a bare `create` in `main` raises `Duplicate!` on the second
  run, and a `then` block runs only on the first. Set up data with
  get-or-create, and test with `--data=` to start empty.
- The store has no migration. A build whose entity declarations differ from
  those that wrote the file stops with exit status 2 and the message
  `the database was written by a build with different declarations`.
