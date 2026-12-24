# RITE in brief, with its mapping to Ritchie (judge only)

RITE (Reliable Interaction with Typed Endpoints, v1.0) is an architectural
style for distributed applications in one datacenter. Ritchie implements
it; the table at the end states which parts its runtime provides.

## Units

- **Endpoint**: unit of ownership, failure isolation, and contract
  (methods, typed errors, events, interaction mode). Not necessarily a
  deployment, code, or team unit. Addressed by a stable name.
- **Service**: stateless logic and orchestration. **Entity**: owns
  instances (mutable records with a version) and their per-instance
  invariants. **Stream**: durable ordered log of immutable events.
  **Collection**: read-only view derived from entity changes, for queries
  over many instances; eventually consistent.
- All mutable business state lives in entity instances; every entity has
  a change (CDC) stream published by the runtime.

## Constraints

- **C1** Endpoints fail independently.
- **C2 Single ownership**: each piece of state has one owner and one
  writer at a time; others act through its methods, not its storage.
  Copies built from its change stream belong to the reader.
- **C3 Invariant rule**: each invariant is enforced inside one endpoint
  over its own state. A need for a cross-endpoint transaction means the
  boundary is wrong: merge the units, or design for eventual consistency.
- **C4 Explicit interaction modes**: invocation (RPC waits; messaging
  hands over custody) and activation (runtime delivers a stream event to a
  consumer with its own durable position). No per-call protocols.
- **C5 Idempotent mutations**: each interaction has an identity kept
  across retries; downstream identities derive from it; the destination
  applies a mutation at most once and returns the stored outcome.
- **C6 Time-bounded calls**: every call has a deadline; downstream budget
  stays within what remains; long work goes asynchronous.

## Semantics worth checking

- Three outcomes: completed (result or domain error), not completed
  (nothing changed), unknown (may have changed). Unknown is the default
  under doubt and must be handled, not treated as failure.
- An entity call is atomic and serialisable over its participants and
  makes no external calls; emitted events commit with its state
  (transactional outbox).
- Multi-entity work is the application's: order of steps, compensation of
  partial completion, recovery after a crash.
- Consumers: per-context order, retries, then abandonment or quarantine;
  replay from a retained position; a handler may run again, so its
  downstream effects must be idempotent.
- Additive schema changes are safe; breaking ones need a new version.

## Mapping to Ritchie

| RITE | Ritchie | Provided by the runtime |
|---|---|---|
| Service | `@Name {}` with methods | the unit yes; its logic is the program's |
| Entity, instance, invariants | `$T`, `__invariants()`, `Rejected!` | enforcement yes; choice of entities no |
| Atomic multi-instance call | entity method over instances of its own type: `self`, `$T` / `$T[]` parameters, and the instances it looks up, creates, or reaches through a `$T` field | within one entity type only |
| Stream, publication, ordering context | `~>`, event key | yes |
| Activation, consumer position, quarantine, replay | consumer `<~`, `rewind` | yes; a failed or interrupted event goes to the quarantine and is not attempted again |
| CDC stream | `$T~>` | yes |
| Collection | projection with `from`/`select`, queries `%` | yes; views are declared in the program |
| Messaging | `->` | delivery yes; durable custody no (lost on process end) |
| Identity, derived identity, dedup | `unique` fields, get-or-create, state checks in entity methods | no; the program's own code |
| Deadline and budget | 2 s per request and per service call that `main` issues, or the `budget` of a route; a nested call ends before its caller; `Cancelled!`, `Unmodified!`, `Unverified!` | budgets and their errors yes |
| Three outcomes | catalog errors; `Unverified!` is unknown | classification yes; handling no |
| C2 across modules | `::` exposes methods, services, streams, projections only | yes, by the compiler |
| Partition, sharding, placement | one process, one SQLite file | not applicable to one process |

Outside the build: admission control and rate limits, caller identity,
durable messages, resumption of an in-flight service call after restart,
transactions across entity types.

