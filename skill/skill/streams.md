Read this file when code reacts to changes that other code commits, through streams and consumers, change streams, or delayed and recurring events.

# Streams and consumers

## Publishing and consuming

```ritchie
// flow/flow.ri
Moves~> {
    Added {
        $Bin# #bin
        $Bin# source
        Decimal amount
    }
    Voided { $Bin# bin }
}

$Bin {
    unique Int number
    Decimal amount
}

$Bin.add($Bin# source) { Moves~>Added { bin: self.id, source: source, amount: self.amount } }

$Bin.void() { Moves~>Voided { bin: self.id } }

@Bins {}

@Bins.add(Int number, Decimal amount) {
    $Bin b = $Bin[number: number] else create $Bin { amount: amount }
    b.add(b.id)
}

@Bins.void(Int number) { $Bin[number: number].void() }
```

```ritchie
// app/main.ri
$Tally {
    unique String name
    Decimal added = 0.00
    Int voided = 0
}

$Tally.add(Decimal a) { self.added += a }
$Tally.void() { self.voided += 1 }
$Tally.line() -> String { return f"added {self.added}, voided {self.voided}" }

@Books {}

@Books.sum(Added e) <~ flow::Moves {
    $Tally t = $Tally[name: "sum"] else create $Tally {}
    t.add(e.amount)
}

@Books.journal(e) <~ flow::Moves {
    $Tally t = $Tally[name: "journal"] else create $Tally {}
    match e {
        case flow::Moves~>Added a => t.add(a.amount)
        case flow::Moves~>Voided v => t.void()
    }
}

@Books.settled() -> Bool {
    return flow::Moves~>.lag(@Books.sum) == 0 and flow::Moves~>.lag(@Books.journal) == 0
}

main() {
    flow::@Bins.add(1, 30.00)
    flow::@Bins.add(2, 12.50)
    flow::@Bins.void(2)
    for not @Books.settled() { r::Clock.sleep(10ms) }
    print($Tally[name: "sum"].line())           // added 42.50, voided 0
    print($Tally[name: "journal"].line())       // added 42.50, voided 1
}
```

**Streams and publication**

- `Moves~> { ... }` declares a stream as a closed list of events, each declared
  like a struct with the type `Moves~>Added`.
- The statement `Moves~>Added { ... }` publishes an event, and `Moves~> e` a value
  `e` of an event type. In an entity method, the publication commits with the
  method's changes.
- Only the declaring module publishes (`module.unpublished-member`), so `app`
  changes `flow` through its service.

**Consumers**

- `@Books.sum(Added e) <~ flow::Moves { ... }` declares a consumer, a service
  method without a result that the runtime calls once for each event of that
  type. Another module also writes the bare event type, and `flow::Added e` is
  rejected.
- A consumer with an untyped parameter, `@Books.journal(e)`, receives every
  event and selects with `match e` and arms such as
  `case flow::Moves~>Added a`. It needs an arm for each event or an `any` arm.
- A stream with one event takes only the typed form.
- An entity method cannot consume a stream, so a consumer changes state through
  entity methods.

**Position and lag**

- Each consumer has its own stored position. A new consumer starts with the
  first event published after the first run of the build that contains it.
- `flow::Moves~>.lag(@Books.sum)` counts the events that one consumer has not
  settled. Only the consumer's module calls it.
- The lag leaves out events in the quarantine and delayed events that are not
  due. Code that waits for a consumer polls the lag only when neither can
  occur, and otherwise polls a query of the unprocessed instances
  (`design.md`).

**Keys**

- An event with one field of an identifier type `$T#` is keyed by that field.
  With two such fields, `#` marks the key, as in `$Bin# #bin` above.
- `#` also makes an `Int`, `String`, or `UUId` field, or a distinct type over
  one, the key, as in `Tick { String #name }`.
- An event without a declared key that an entity method publishes is keyed by the
  publishing instance.
- A consumer receives the events of one key one at a time in commit order, and
  events of other keys concurrently.

**Limits**

These environment variables set the limits of every consumer in a run:

- `RITCHIE_ACTIVATION_DEADLINE_MS` limits the time that a consumer takes for one
  event. The default is 30000 ms.
- `RITCHIE_ACTIVATION_WORKERS` is the number of events that a consumer executes
  at a time. The default is 8.
- `RITCHIE_ACTIVATION_WINDOW` is the number of unsettled events that a consumer
  holds in memory. The default is 256.

## Change streams

```ritchie
$Step {
    unique Int number
    String state
}

$Step.move(String state) { self.state = state }
$Step.drop() { self.archive() }

@Hub {}

@Hub.watch(e) <~ $Step~> {
    print(f"version {e.version}: {e.state.state} {e.archived}")
}

@Hub.settled() -> Bool { return $Step~>.lag(@Hub.watch) == 0 }

main() {
    $Step s = create $Step { number: 1, state: "new" }
    s.move("done")
    s.drop()
    for not @Hub.settled() { r::Clock.sleep(10ms) }
}
```

Every entity type has a change stream `$Step~>` with one event per commit. The
program prints versions 1 to 3, the last with `archived` true. The event has
`id`, `version`, `archived`, and `state`, which holds the fields after the
commit. Only the declaring module consumes a change stream.

## Failures and replay

A consumer executes once for each event. Its event goes to the quarantine of
the consumer, with a line on standard error, when the consumer returns an
error, takes longer than 30 s, or is executing when the process ends. Changes
that it committed stay, and the next event follows.

Split work that can take longer than 30 s into batches. Each batch is one event,
and the consumer publishes the next event while a query with a `limit` finds
unprocessed instances:

```ritchie
@Boxes.run(Run e) <~ Runs {
    for b in %open(e.day, 100) { $Box[b.id].close(e.day) }
    if count(%open(e.day, 1)) > 0 { Runs~>Run { day: e.day } }
}
```

`close` stores that the instance was processed for `e.day`, so the event needs no
position. A method whose caller relies on the processed instances returns only
when the query has no rows (`design.md`).

`Runs~>.rewind(@Boxes.run)` makes the consumer execute every retained event
again. Use it for a consumer that maintains a stored copy for reading.

## Delayed and recurring events

```ritchie
Ticks~> {
    Note { Int #slot }
    Beat { String #name }
}

$Pulse {
    unique String name
    Int beats = 0
}

$Pulse.beat() -> Int {
    self.beats += 1
    return self.beats
}

$Pulse.beats() -> Int { return self.beats }

@Hub {}

@Hub.start(Int ms) {
    $Pulse[name: "p"] else create $Pulse {} then {
        Ticks~>Note { slot: 1 } after ms * 1ms
        Ticks~>Note { slot: 2 } after ms * 1ms
        Ticks~>Note.cancel(2)
        Ticks~>Beat { name: "p" } every ms * 1ms
    }
}

@Hub.note(Note n) <~ Ticks { print(f"note {n.slot}") }

@Hub.beat(Beat b) <~ Ticks {
    if $Pulse[name: b.name].beat() >= 3 { Ticks~>Beat.cancel(b.name) }
}

main() {
    @Hub.start(50)
    for $Pulse[name: "p"].beats() < 3 { r::Clock.sleep(10ms) }
    r::Clock.sleep(150ms)
    print($Pulse[name: "p"].beats())            // note 1, then 3
}
```

- `... after 15m` publishes the event once the delay has passed. `... every 1h`
  publishes it once per period until a cancellation. A delay is any `Duration`
  expression, such as `ms * 1ms`.
- `Ticks~>Note.cancel(key)` withdraws the pending events of that type with that
  key, so a delayed event declares a key.
- An entity method publishes a delayed event in the commit of its change, and
  `cancel(self.id)` there withdraws by the instance.
- An event already published is not withdrawn, so its consumer checks the
  stored state before it acts.
- The consumer executes shortly after the delay has passed. To report whether a
  deadline has passed or all work is finished, read the state that the consumer
  sets, or query for unprocessed instances whose deadline has passed. The clock
  alone can report completion before the consumer has executed.
- Pending events are stored. One that fell due while no process ran fires when
  the next run starts.
- Each run of `main` schedules again, so schedule in the `then` block of a
  get-or-create, which runs once per database.
