# Native guarantees

The guarantees that the Ritchie runtime gives a program that keeps its state
in entities and does its asynchronous work through streams, timers, and the
gateway. A program in any language has a guarantee when its own code, a
library it uses, or a database it uses gives it, for all the state and
operations that need it. A Ritchie program has a guarantee only where it
uses the construct that gives it, and has I08, I09, and I13 only through
its own code, as a program in any other language does. The exception is
I14: the runtime puts every service call and request under a time budget
that the program text cannot remove, ends a nested call before its caller
so that the caller can handle the failure, and reports an unknown outcome as `Unverified!`
whether or not the program handles it, so every Ritchie program has I14.

| ID | Guarantee | In Ritchie |
|---|---|---|
| I01 | Durable state: every committed change survives a process restart. | entities |
| I02 | Atomic operations: an operation that fails part way stores none of its changes. | an entity method is one transaction |
| I03 | Invariants: a business rule is checked before each commit, and a change that breaks it stores nothing. | `__invariants()` |
| I04 | No lost updates: concurrent changes of one record each apply to the committed state. | calls on one instance execute one after the other |
| I05 | Several records of one type change together or not at all. | an entity method, over the instances of its own type that it takes as parameters, looks up, creates, or reaches through a field |
| I06 | A state change and the events or messages it causes commit together. | a publication in an entity method |
| I07 | Events about one subject are processed in the order of their commits. | the ordering key of an event |
| I08 | A failed handler of asynchronous work is retried with a growing pause, then set aside for inspection. | the program's own code: the runtime sets the event of a failed consumer aside in the quarantine and does not attempt it again |
| I09 | A handler interrupted by a crash resumes without repeating its changes. | the program's own code, such as a routine at start-up that finds unfinished work in stored state: the runtime sets the event of an interrupted consumer aside in the quarantine and does not resume it |
| I10 | Past events can be processed again after a fix. | `rewind` over retained events |
| I11 | Every change to a record is kept as a version with its state. | the change stream `$T~>` |
| I12 | Delayed and periodic work survives a restart. | `after` and `every` publications |
| I13 | A repeated request or call does not repeat its effect. | the program's own code, such as a method that compares a request with its present state, or a get-or-create on a unique key: the runtime keeps no receipts of calls or requests |
| I14 | A remote call is bounded in time, and a write that may or may not have happened is reported as unknown. | the time budget, `Cancelled!` and `Unverified!` |
| I15 | A business key is unique: a second creation with the same key is refused. | a `unique` field and `Duplicate!` |

A guarantee applies to a problem when its text, up to the stage assessed,
gives an occasion for it: records that change, work done later or by
another party, a figure for concurrent use, a partner or device that answers
late. Applicability is decided once per problem from its text, and it is
the same for the three languages.

Each applicable guarantee of a program is `provided`, `partial` (given for
some of the state or operations that need it, not all), or `missing`. A
missing guarantee deducts one point and a partial one half a point.
