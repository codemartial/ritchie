Read this file when a program hands work to a service or entity method without waiting for its result, with `->` messages.

# Messaging

```ritchie
$Count {
    unique String name
    Int total = 0
}

$Count.add(Int n) { self.total += n }
$Count.total() -> Int { return self.total }

@Notes {}

@Notes.write(String note) {
    r::Clock.sleep(100ms)
    print(f"note: {note}")
}

main() {
    $Count c = $Count[name: "hits"] else create $Count {}
    @Notes->write("started")
    c->add(2)
    print("sent")                               // before the note line
    for $Count[c.id].total() < 2 { r::Clock.sleep(5ms) }
    print("counted 2")
}
```

`@Notes->write("started")` sends a message to a service method, and `c->add(2)`
to an entity method. Any such method also accepts calls with `.`. The sender
continues once the destination's channel accepts the message. A run ends after
every accepted message has executed.

## What the sender receives

- The sender receives neither the result nor the errors of the destination.
  `Int k = @Hub->twice(2)` gets `expression.arity` with the message
  `The call yields no value`.
- A declared error or a built-in error, such as `Unavailable!`, ends the
  message and is written to standard error, as in
  `the message to Hub.check ended with Bad!`. The next message runs.
- When the sender needs the outcome, the destination publishes an event
  (`streams.md`) or sends a message back.

## Channels

```ritchie
@Slow {}

@Slow.work(Int n) { r::Clock.sleep(200ms) }

main() {
    Int refused = 0
    for n in range(10) {
        @Slow->work(n) handle Rejected! => { refused += 1 }
    }
    print(refused)                              // 0
}
```

- Each destination has a channel that holds 64 messages and executes 4 at a
  time. Messages to one destination execute in no stated order.
- A send to a full channel raises `Rejected!` at the send.
- `RITCHIE_MESSAGE_CAPACITY` sets the capacity, and `RITCHIE_MESSAGE_WORKERS`
  the number that execute at a time. With a capacity of 2, the program above
  prints a number above 0.

## Limits

- Messages are kept in memory. A message on a channel is lost when the process
  is killed.
- A message cannot be delayed: `@Notes->write("x") after 1s` is a syntax error.
- Use an event with a consumer (`streams.md`) for work that must not be lost,
  runs in key order, or runs later.
