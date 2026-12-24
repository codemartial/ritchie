Read this file before choosing the modules, entities, and constructs of a program in which several services or callers change shared stored data, and before any change that concerns more than one entity.

# System design

## Entity types and transactions

- Declare one entity type for each kind of record that has its own rules.
- One transaction changes instances of one entity type. An operation on
  several types is a sequence of method calls that commit separately.
- Store all the values that a rule compares, such as a limit and the amount
  used, in instances of one entity type, and compare them in one method of that
  type. Splitting them across types requires a provisional state, which gives
  concurrent callers wrong errors.
- Store data that always changes with its owner as a struct in the owner.
- Limits on two entity types need two calls, and a compensating method that
  undoes the first when the second fails.
- Keep entities small. Calls on one instance execute one after another, and
  calls on different instances overlap.
- Do not enforce a limit with a query that counts rows and a later `create`,
  because two concurrent requests can both count first.
- Data that one entity or module holds about another can be out of date, so
  their commits can conflict. Choose which one resolves the conflict and
  stores the correction, such as a rejected or expired status.

In this program, `$Bin.take` enforces the capacity limit, `$Crate` stores its
bin and whether it was sent, and the consumer `@Books.enter` creates an
`$Entry` for each `Sent` event:

```ritchie
Full! {}

Crates~> {
    Sent {
        $Crate# #crate
        Int number
        Int parts
    }
}

Share {
    Int crate
    Int parts
}

$Bin {
    unique String label
    Int size
    Share[] shares = []
}

$Bin.take(Int crate, Int parts) -> none | Full! {
    Int used = parts
    for s in self.shares {
        if s.crate == crate { return }                  // already reserved
        used += s.parts
    }
    if used > self.size { return Full! }
    self.shares = append(self.shares, Share { crate: crate, parts: parts })
}

$Bin.release(Int crate) {                               // idempotent
    Share[] rest = []
    for s in self.shares { if s.crate != crate { rest = append(rest, s) } }
    self.shares = rest
}

$Crate {
    unique Int number
    Int parts
    String bin = ""
    Bool sent = false
}

$Crate.bin() -> String { return self.bin }

$Crate.pack(String label) -> String {                   // returns the assigned bin
    if self.bin == "" { self.bin = label }
    return self.bin
}

$Crate.send() {
    if self.bin == "" or self.sent { return }
    self.sent = true
    Crates~>Sent { crate: self.id, number: self.number, parts: self.parts }
}

@Yard {}

@Yard.pack(Int number, Int parts, String label) -> none | Full! {
    $Crate c = $Crate[number: number] else create $Crate { parts: parts }
    if c.bin() != "" { return }                         // already packed
    $Bin b = $Bin[label: label]
    b.take(number, parts)
    if c.pack(label) != label { b.release(number) }     // compensation
}

@Yard.send(Int number) { $Crate[number: number].send() }

$Entry {
    unique Int crate
    Int parts
}

%entries() -> %Entry { from $Entry e }

@Books {}

@Books.enter(Sent e) <~ Crates { $Entry[crate: e.number] else create $Entry { parts: e.parts } }

@Books.entries() -> Int {
    for Crates~>.lag(@Books.enter) > 0 { r::Clock.sleep(5ms) }
    return count(%entries())
}

main() {
    $Bin[label: "a"] else create $Bin { size: 10 }
    @Yard.pack(1, 4, "a")
    @Yard.pack(2, 7, "a") handle Full! => print("full")
    @Yard.send(1)
    print(@Books.entries())                             // 1
}
```

## Operations on several entities

- **Waiting**: a service method waits for the calls that determine its result.
  If its caller relies on a consumer's work, or the method itself uses data
  that a consumer writes, it first polls until the consumer has finished, as
  `@Books.entries` does. Put the loop in that method, because a query does not
  wait for an earlier call of a service method that only reads.
- **Events**: an entity method publishes an event for the effects of its change
  on other entities. The event states what happened, and the entity has no
  field or call for each consumer.
- **One commit**: set a field that marks work as requested in the commit that
  stores the request, as `$Crate.send` sets `sent` and publishes the event. A
  `create` or a publication in a later call can fail and lose the request.
  The event carries the values that the consumer needs.
- **Compensation**: when a later call returns an error, the service undoes the
  committed changes, as `@Yard.pack` does with `$Bin.release`.
- **Idempotence**: each method compares its arguments with the stored state and
  does nothing when the change is already present. A reservation stores the key
  of its request, as `Share` stores the crate number, so two concurrent requests
  for one crate reserve capacity once. Release it only when the crate is not
  assigned to this bin, because the other request may have succeeded.
- **Outdated rows**: an instance may have changed since a query returned it. Its
  method returns an error declared for this case alone, and the service repeats
  the query and the call.
- **Several results**: when an operation completes after several results, one
  entity records them, and the method that records the last one completes the
  operation. A query after each result can miss the completion, because its rows
  may lack the last two results.
- **Event order**: consumers of one stream have separate positions, so one can
  handle an `Ended` event before another has handled the `Began` event of the
  same key. Put steps that must execute in order in one untyped consumer with a
  `match`.

## Recovery after a restart

A program that must finish interrupted work after a restart stores which work
is unfinished. Change the program above as follows:

- `$Crate` gets the field `Bool open = false`.
- `$Crate.send` sets `open` and calls `self.tell()` instead of publishing.
- `@Books.entries` waits until `%open()` has no rows.
- `main` first calls `recover()`.

```ritchie
$Crate.tell() { Crates~>Sent { crate: self.id, number: self.number, parts: self.parts } }
$Crate.booked() { self.open = false }

%open() -> %Crate {
    from  $Crate c
    where c.open == true
}

%bins() -> %Bin { from $Bin b }

@Books.enter(Sent e) <~ Crates {
    $Entry[crate: e.number] else create $Entry { parts: e.parts }
    $Crate[e.crate].booked()                            // the last step
}

recover() {                                             // the first call of main
    for c in %open() { $Crate[c.id].tell() }
    for b in %bins() {
        for s in b.shares {
            if $Crate[number: s.crate].bin() != b.label { $Bin[b.id].release(s.crate) }
        }
    }
}
```

- `recover()` republishes unfinished events for every consumer, because an
  event whose consumer is executing when the process ends is not delivered
  again.
- It also updates stored copies: each source publishes its present state, and
  the copy deletes records that its sources no longer have.
- It completes work whose event was committed, and undoes the changes of a
  request that ended between two commits, because the caller got no result. No
  entity records the progress of a request. An operation that lasts longer than
  one request gets an entity with a status field.
- `open` tracks the event and not one consumer. An entity that can change again
  before the consumer has finished counts its changes, and the consumer passes
  back the count that it handled.
- A long-running program republishes unfinished work from a recurring event.

## Copied data

Store the identifier `$T#` of another entity and read its data when needed.
Copy a value that must stay as it was, such as the price at the time of an
order.

A copy that must follow its source can miss a change between the read and the
`create`, so the service reads the source again after the `create` and passes
the value to the copy. Updates can arrive in either order, so the source counts
its changes in a version field, and the copy accepts only a higher version.

## Reading

- Methods that read do not change stored data.
- Search, filter, sort, group, and limit in the query, so that the program
  receives only the rows that it shows.
- A query returns the current state. To report an earlier state, store records
  with their times, such as one entity for each change.
- Maintain a stored copy for reading only when a query cannot give the result,
  for example across modules that must not depend on each other.

## Choosing constructs

| Need | Construct |
|---|---|
| One operation changes several instances of one entity type atomically | an entity method, which runs in one transaction. Use it only when separate commits do not suffice |
| Other code, also in other modules, reacts to a change | an event on a declared stream, published by the entity method that makes the change |
| Code runs after every change of an entity type, creation included | a consumer of its change stream, in the same module |
| The caller does not wait for the work, and the work may be lost when the process ends | a message |
| Code runs after a delay | a delayed event, whose consumer calls a method that checks the stored state. The method that changes the state publishes the event |
| Several independent reads in one request | service calls without a use of a result between them (`services.md`) |

## Modules

- A module contains the entities whose rules change together. Other modules
  call only its service.
- It publishes events on its own stream and does not depend on their consumers.
- Module dependencies have no cycle. When two modules need each other's events,
  one calls the service of the other, or a third consumes both streams.
