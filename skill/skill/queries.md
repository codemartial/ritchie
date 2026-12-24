Read this file when a program reports over stored entities with `%` views and queries, serves a list that readers search, filter, sort, and page through, or lets another module read its data.

# Views and queries

`entities.md` describes the stored instances that queries read.

```ritchie
Size { SMALL, LARGE }

Size.text() -> String { return f"{self}" }

$Owner {
    unique String name
    String town
}

$Crate {
    unique Int number
    $Owner# ownerId
    Decimal weight
    Size size
    Bool sealed
}

$Crate.seal() { self.sealed = true }

%CrateLine {
    from   $Crate c
    select { number: c.number, weight: c.weight, sealed: c.sealed }
}

%heavy(Decimal floor) -> %CrateLine {
    from  %CrateLine l
    where l.weight >= floor and l.sealed == true
    sort  l.weight desc
}

%open() -> %Crate {
    from  $Crate c
    where c.sealed == false
    sort  c.size, c.number desc
}

%Load {
    String name
    Int crates
    Decimal weight
}

%loads() -> %Load {
    from   $Owner o, $Crate? c
    where  c.ownerId == o.id and c.sealed == true
    group  by o
    select { name: o.name, crates: count(c), weight: sum(c.weight) }
    sort   name
}

%heaviest(Decimal floor) -> %Load {
    from   $Owner o, $Crate c
    where  c.ownerId == o.id
    group  by o
    select { name: o.name, crates: count(c), weight: sum(c.weight) }
    having weight > floor
    sort   weight desc, name
}

%Name { String name }

%idle() -> %Name {
    from   $Owner o
    where  not exists($Crate c where c.ownerId == o.id)
    select { name: o.name }
}

%towns() -> %Name {
    from   $Owner o
    select distinct { name: o.town }
}

@Yard {}

@Yard.sealAll() -> Int {
    Int n = 0
    for r in %open() {
        $Crate[r.id].seal()
        n += 1
    } handle { Unavailable! => return -1 }
    return n
}

main() {
    $Owner ana = create $Owner { name: "Ana", town: "Pune" }
    $Owner ben = create $Owner { name: "Ben", town: "Pune" }
    create $Owner { name: "Cy", town: "Izmir" }
    create $Crate { number: 1, ownerId: ana.id, weight: 150.00, size: Size.LARGE, sealed: true }
    create $Crate { number: 2, ownerId: ana.id, weight: 20.00, size: Size.SMALL, sealed: false }
    create $Crate { number: 3, ownerId: ben.id, weight: 80.00, size: Size.LARGE, sealed: true }
    create $Crate { number: 4, ownerId: ben.id, weight: 5.00, size: Size.LARGE, sealed: false }
    for l in %heavy(50.00) { print(f"{l.number}: {l.weight}") }      // 1: 150.00, 3: 80.00
    for c in %open() { print(c.number) }                            // 4, 2
    for r in %loads() { print(f"{r.name} {r.crates} {r.weight}") }   // Ana 1 150.00, Ben 1 80.00, Cy 0 0
    for r in %heaviest(100.00) { print(r.name) }                    // Ana
    for n in %idle() { print(n.name) }                              // Cy
    print(count(%towns()))                                          // 2
    print(@Yard.sealAll())                                          // 2
    print(count(%heavy(0.00)))                                      // 4
}
```

## Declarations

- `%heavy(Decimal floor) -> %CrateLine` declares a query, which returns the rows
  of a projection. Its first letter is lowercase, and `%Heavy(...)` gets
  `syntax.unexpected-token`.
- `%Crate` is the implicit projection of `$Crate`. A query that returns it from
  `$Crate c` needs no `select`. Its rows have every field and `id`, read as
  `r.number` and `r.id`, and `$Crate[r.id]` looks the instance up, as in
  `sealAll`.
- `%Load { ... }` declares columns only. A query that returns it builds its rows
  with `select`.
- `%CrateLine`, a projection with `from` and `select`, is a view.
  `%CrateLine.unsealed() { from %CrateLine x where ... }` declares a query
  method on it.

## Clauses

The clauses are `from`, `where`, `group by`, `select`, `having`, `sort`, and
`limit`, in this order.

- **where**: accepts `contains`, `startsWith`, `endsWith`, `toLower`, and
  `toUpper`. It continues on the next line only inside parentheses.
- **select**: an entry is a field path, an aggregate, or `bucket(...)`. A call
  such as `toUpper(o.town)` is a syntax error.
- **sort**: takes several keys, refers to select columns in a query with
  `select`, and orders an enum by the text of its members.
- **Joins**: an identity field links two sources, as in
  `where c.ownerId == o.id`. A source marked `$Crate? c` keeps rows of the other
  sources that have no match, with `count(c)` zero and `sum` printing `0`.
- **Aggregates**: `count`, `sum`, `avg`, `min`, `max`, and
  `count(distinct c.ownerId)`. A query with aggregates and no `group by`
  returns no row when its source is empty.
- **group by**: returns only groups that have rows. To report keys without rows
  too, store the groups in a dictionary, as `got[t.name] = t.parts` in a loop
  over `%totals()` below, and print `got.get(k) ?? 0` for each key.
  `group by bucket(h.at, 1h)` groups `DateTime` values by hour.
- **Reserved words**: a query parameter `from` and a sort key `group` are read
  as clauses, with the message `Add a query path`.

## Reading the rows

- A query reads each source at one snapshot taken when the call starts. A row
  that the loop body creates or changes is not a row of the loop.
- A row may be out of date when the body uses it, so the entity method that the
  body calls checks the condition again.
- A query loop needs no handler. A handler on the loop covers its body. To
  handle a failure of the query itself, put the loop in a block with a handler:
  `{ for r in %q() { ... } } handle { Unavailable! => return -1 }`.
- Outside a loop, a query call such as `count(%heavy(0.00))` returns every row
  as an array.
- An entity method cannot run a query.
- `RITCHIE_QUERY_DEADLINE` limits the time in which a query loop fetches all its
  rows, as in `500ms` or `5s`. The default is `1s`. After that time, the next
  fetch fails with `Cancelled!`.
- `RITCHIE_QUERY_BATCH` is the number of bytes of rows that a query loop fetches
  at a time. The default is 65536.

## A list to search and page through

```ritchie
Size { SMALL, LARGE }

Size.text() -> String { return f"{self}" }

Size[] SIZES = [Size.SMALL, Size.LARGE]

$Box {
    unique Int number
    String label
    Int parts
    Size size
}

%BoxLine {
    from   $Box b
    select { number: b.number, label: b.label, parts: b.parts, size: b.size }
}

%find(String text, Int least, Size[] sizes, Int parts, Int number, Int rows) -> %BoxLine {
    from  %BoxLine l
    where (contains(toLower(l.label), toLower(text)) and l.parts >= least
        and l.size in sizes
        and (l.parts < parts or (l.parts == parts and l.number > number)))
    sort  l.parts desc, l.number
    limit rows
}

@Boxes {}

@Boxes.list(String text = "", Int least = 0, Size[] sizes = [],
        Int parts = 1000000, Int number = 0) -> %BoxLine[] {
    Size[] wanted = sizes
    if count(sizes) == 0 { wanted = SIZES }
    return %find(text, least, wanted, parts, number, 2)
}

main() {
    create $Box { number: 1, label: "Blue lamp", parts: 4, size: Size.SMALL }
    create $Box { number: 2, label: "Red Lamp", parts: 9, size: Size.LARGE }
    create $Box { number: 3, label: "Lamp oil", parts: 9, size: Size.LARGE }
    create $Box { number: 4, label: "Rope", parts: 7, size: Size.SMALL }
    %BoxLine[] page = @Boxes.list(text: "lamp")
    for l in page { print(l.label) }                    // Red Lamp, Lamp oil
    %BoxLine last = page[count(page) - 1]
    for l in @Boxes.list(text: "lamp", parts: last.parts, number: last.number) {
        print(l.label)                                  // Blue lamp
    }
    for l in @Boxes.list(sizes: [Size.SMALL]) { print(l.label) }  // Rope, Blue lamp
}
```

**Optional filters.** Each comparison in `where` has a field among its operands.
Disable a filter with an argument that every row satisfies: an empty string for
`contains`, 0 for a minimum, or an array of every enum member. `in` with an
empty array matches no row, so `list` replaces it. A filter without such an
argument, such as `l.ownerId == owner`, needs a second query, and the service
chooses between the two.

**Paging.** End the sort with a unique key, so that the order is the same in
every call. A page starts after the sort keys of the last row of the previous
page. For `sort l.number` the condition is `l.number > number`. For two keys it
is the one above, with `<` for a `desc` key. The first page passes values that
sort before every row, such as 1000000 for `parts`.

## Views across modules

```ritchie
// store/store.ri
$Owner {
    unique String name
}

$Crate {
    unique Int number
    $Owner# ownerId
    Int parts
}

%OwnerLine {
    from   $Owner o
    select { ownerId: o.id, name: o.name }
}

%CrateLine {
    from   $Crate c
    select { number: c.number, ownerId: c.ownerId, parts: c.parts }
}

%CrateLine.small() {
    from  %CrateLine x
    where x.parts < 3
}

@Yard {}

@Yard.add(Int number, String name, Int parts) {
    $Owner o = $Owner[name: name] else create $Owner {}
    create $Crate { number: number, ownerId: o.id, parts: parts }
}
```

```ritchie
// app/main.ri
%Total {
    String name
    Int parts
}

%totals() -> %Total {
    from   store::%CrateLine x, store::%OwnerLine o
    where  x.ownerId == o.ownerId
    group  by o.name
    select { name: o.name, parts: sum(x.parts) }
    sort   name
}

main() {
    store::@Yard.add(1, "ana", 2)
    store::@Yard.add(2, "ana", 5)
    store::@Yard.add(3, "ben", 1)
    for x in store::%CrateLine.small() { print(x.number) }     // 1, 3
    for t in %totals() { print(f"{t.name} {t.parts}") }        // ana 7, ben 1
}
```

- Another module can use a view in its own queries and call its query methods, as
  `store::%CrateLine.small()`. It cannot read the entity, its implicit
  projection, or a free query such as `store::%all()`
  (`module.unpublished-member`).
- A view has only `from` and `select`, and a view without `select` gets
  `Add a select clause`. Its columns are fields of its own entity. Include an
  identity field such as `ownerId`, so that a query can join two views.
