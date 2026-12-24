---
name: ritchie-profile
description: >
  Language profile for applying the Balanced Coupling model to programs written in Ritchie
  on a RITE runtime. Use when the reviewed or designed code consists of `.ri` files and a
  `*.ritchie.toml` project file. States where integration evidence is found in Ritchie, how
  distance is measured, how whole-application type checking is treated, which remedies the
  language accepts, and how findings are attributed to the design or to the language.
user-invocable: false
---

# Ritchie profile for the Balanced Coupling model

This profile applies when the code under review is Ritchie. The Balanced Coupling model
itself is unchanged. The profile states where its three dimensions are observed in a
Ritchie program, and it adds an attribution to every finding so that a review rates the
design and the language separately.

## 1. Constructs

| Notation | Construct |
| --- | --- |
| `[modules]` in `*.ritchie.toml` | A module. It is a namespace with its own types, and the module dependency graph is acyclic. |
| `$Order { ... }` | An entity type. Each entity has an identity, `$Order#`. |
| `$Order.place() { ... }` | An entity method. It executes as one serializable transaction over entities of one entity type. |
| `$Order.__invariants()` | A condition that every transaction of the entity type preserves. |
| `@Orders.place(...)` | A method of a service. A service holds no state and its method is not a transaction. |
| `Orders~> { Placed { ... } }` | A stream with a closed list of events. |
| `Orders~>Placed { ... }` | A publication. In an entity method it commits with the state change. |
| `@Svc.m(Placed e) <~ orders::Orders` | A consumer. The runtime activates it once per event. |
| `$Order~>` | The change stream of an entity type. |
| `%OrderLine { from ... select ... }` | An explicit projection. `%Order` is the implicit projection with every field. |
| `@Svc.m(...)` and `@Svc->m(...)` | A call, which returns the result and the errors, and a message, which returns neither and is not stored. |
| `r::@Gateway.external(method: ...)` | Registration of a service method as an HTTP route. |
| `orders::@Orders.place` | A reference to a declaration of another module. |

## 2. Correspondence with domain-driven design

The correspondence is a starting assumption that the reviewer checks against the code.

| DDD concept | Usual Ritchie form | What the reviewer checks |
| --- | --- | --- |
| Subdomain | No construct | The user states the subdomains. One module per subdomain is guidance, and a program can depart from it. |
| Bounded context | Module | Whether the module holds one model. Two unrelated models in one module are low cohesion, and one model divided over two modules is model coupling at module distance. |
| Aggregate | One entity with its values | Whether the invariants of the entity type cover what the business treats as one consistent unit. |
| Application service | Service | Whether the service only coordinates. A business rule in a service method executes outside a transaction. |
| Domain event | Event of a stream | Whether the event states a business fact with its own fields or copies the fields of the entity. |
| Open host service, published language | Service methods, events, and explicit projections that other modules reference | Whether these carry less knowledge than the model behind them. |
| Anti-corruption layer | A consumer or service method of the consuming module that converts upstream data into entities of that module | Whether upstream types appear beyond that consumer or method. |
| Read model | Explicit projection, or an entity type that consumers maintain | Which module owns it. |

## 3. Levels of abstraction and distance

The levels are entity method, entity type, module, project, and external system. A review
states the level at which it operates.

- A service is a declaration inside a module. Two services of one module are at the
  distance of two declarations in one namespace. The word "service" in the model's
  distance scale refers to a separately deployed unit, which has no Ritchie construct.
- The runtime decides placement, replication, and scale. The source does not express a
  deployment topology, so the reviewer does not rate deployment distance between modules
  and does not recommend a split or a merge for throughput.
- The modules of one project are compiled and released together. This lifecycle coupling
  is uniform across the project and is a property of the language.
- Team ownership raises distance as the model describes. The reviewer asks which team
  owns each module.
- The highest distance inside a project is the module boundary. An HTTP client of a
  gateway route is outside the project and at the highest distance overall.

## 4. Integration strength is rated by knowledge

The construct shows where an integration is. The knowledge that the integration carries
determines its strength.

| Evidence | Strength |
| --- | --- |
| A service method whose parameters and result are scalars, identities, or values declared for exchange | Contract |
| An event with fields chosen for its consumers | Contract |
| An explicit projection whose `select` gives a subset chosen for its readers | Contract |
| An event or explicit projection that repeats most fields of the entity | Model |
| A struct or enum of the upstream module that the consumer stores or branches on throughout its code | Model |
| The same business rule, constant, or text code in two modules | Functional |
| An event field that the publisher does not use and carries only because a later consumer needs it | Functional |
| A consumer that is correct only if another consumer has executed first | Functional |
| A sequence of business steps that exists only as the choice of stream in each consumer | Functional, and implicit |
| A change that spans entity types and is expressed with events and consumers | Functional between the two entity types |

Intrusive coupling between modules is rejected by the compiler. Another module does not
read an entity or its implicit projection, does not consume a change stream, does not
publish to a stream, does not convert a distinct type, and does not write the members of
an enum. The reviewer records this once as a language guarantee and searches for the
implicit forms in the table above, which the compiler does not detect.

Every cross-module reference contains `::`, so a search for `::` lists all explicit
integrations of a project.

## 5. Whole-application type checking

The compiler checks every reference between modules, so a change to a declaration fails
the build in each module that uses it. A compile-time dependency between a producer and a
consumer is therefore not by itself evidence of stronger coupling. In a system of
separately built programs, a producer and a consumer agree on the same contract, and a
violation of it fails at run time or produces a wrong result.

For each change scenario that a review considers, the reviewer answers one question.
Suppose the two sides were separately built programs that exchange the same data. Would
the change fail at run time or produce a wrong result?

- If it would, the coupling exists independently of Ritchie. The reviewer rates the
  strength by the shared knowledge as usual and adds nothing for the compile-time
  dependency. The compiler detects the failure before release, which lowers the cost of
  the cascading change, and the reviewer records this under language guarantees.
- If it would not, and the Ritchie build still fails or forces a second module to
  change, the coupling is introduced by the language. The reviewer records it under
  language restrictions.

Examples of the first case are the removal of an event field that a consumer reads and a
change to the type of a service parameter. An example of the second case is a build of
one module that fails because of an error in an unrelated module of the same project. A
stream that gains an event requires no change in a module whose consumers each take one
event. A consumer that selects events with a `match` is a candidate for the second case.
The reviewer confirms a candidate against the compiler or marks it as unverified.

The reviewer applies the same baseline in the other direction. An event integration in
another language is not rated as free of coupling, because its producer and consumer
share the event contract.

## 6. Runtime coupling

- A call returns the result and the errors of the destination. The caller fails when
  the destination fails.
- A message is accepted on a bounded channel and is lost if the process stops. The
  sender learns nothing about the outcome.
- A consumer is activated once per event. An execution that repeats for the same event
  receives the stored outcomes of its earlier calls. An event whose consumer keeps
  failing is quarantined and can be replayed. Events published by one entity reach each
  consumer in commit order, and the consumers of different streams progress
  independently.
- The module of a consumer depends on the module that declares the stream. An
  asynchronous integration therefore has a direction in the dependency graph, and two
  modules do not consume each other's streams.
- The choice between a call and a message is made at the call site. The reviewer rates
  the failure and ordering consequences of the choice and does not treat an asynchronous
  form as evidence of greater design effort.

## 7. Transactions

A transaction changes entities of one entity type. A change that spans entity types is
expressed with events and consumers, inside one module and between modules.

- Inside one module this is functional coupling at low distance, which the balance rule
  rates as high cohesion.
- Between modules it is balanced only when the event is a contract.
- Where the requirements state that two entity types change atomically and the design
  uses events, compensation, or an ordering of calls to approximate it, the reviewer
  reports the intermediate states that a reader or a failure can observe. The finding is
  attributed to the language restriction when Ritchie accepts no atomic form, and to the
  design when one entity type could hold the data.
- Merging two modules does not give their entity types a common transaction.

## 8. Remedies

A recommendation uses a form that the compiler accepts.

- To reduce strength: narrow the `select` of an explicit projection, give an event its
  own fields, exchange identities and scalars in place of upstream structs, or convert
  upstream data in one consumer of the consuming module.
- To remove a pass-through field: let the later consumer read the origin, through its
  stream or its explicit projection.
- To make a step sequence explicit: place it in one module that consumes the streams
  and calls the services of the others.
- To place a rule that concerns two modules: put it in a module downstream of both.
- To reduce distance: move the declarations into one module, or merge entity types
  whose data changes under one invariant.

The following are not available: a cycle of module dependencies, a read of another
module's entity, a transaction over two entity types, and a separate deployment declared
in source.

## 9. Attribution

Every finding and every notable strength carries one attribution.

- **Design choice.** Ritchie accepts an alternative with better balance. Only these
  findings determine the rating of the design.
- **Language restriction.** The imbalance or cost follows from a rule of the language
  and no accepted alternative removes it. The review lists it under "Language
  observations" and states the cost.
- **Language guarantee.** A class of defect is absent, or a failure is detected at
  compile time, because of the language or the runtime. The review lists it under
  "Language observations". It lowers the rated strength or cost where it applies, and it
  is not counted as a merit of the design.

The summary of a review states the three groups separately. A design is compared with
the best design that Ritchie accepts, and the language is compared with separately built
programs that exchange the same data.

## 10. Unverified behaviour

The reviewer marks a finding as unverified when it depends on one of the following.

- The treatment of stored events when the declaration of their event changes.
- Whether a consumer that selects events with a `match` must change when the stream
  gains an event.
- Integration between two Ritchie projects.
- Composition of child entities inside an entity type, which is a proposal.

## 11. Questions for the user

The reviewer asks for the subdomain classification, the team that owns each module, the
streams and routes with consumers outside the project, and the business steps whose
order is expected to change. The reviewer does not ask about deployment topology.
