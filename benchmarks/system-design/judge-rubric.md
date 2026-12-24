# Judge rubric (weights approved 2026-12-09)

One score of 100 points per stage of a track. The judge scores the last
commit of the stage. Cost figures (tokens, steps, wall time, lines of code)
are recorded beside the score and are not part of it, so the report can show
quality and quality per unit of cost separately.

## Criteria

| | Criterion | Points | Evidence | Mechanical support |
|---|---|---|---|---|
| A | Domain model | 20 | code, notes the coder left | — |
| B | Modularity and coupling | 10 | code; `modularity/` skills | access map: what each context's code reaches in another |
| C | Change absorption | 15 | diff against the previous stage | churn, modules created / removed / renamed |
| D | Requirements and edge cases | 15 | code and tests against the stage checklist | build, test count, pass rate |
| E | Consistency and resilience | 10 | code | access map: which files write each storage item |
| F | History, audit, and data governance | 10 | code | — |
| G | Deployment and scale fitness | 10 | code, config, deployment files | — |
| H | Architecture fitness functions | 10 | harness checks on the commit | all of it |

At the start stage C has no previous stage; the other seven criteria are
scaled to 100.

Language leverage counts in full. A quality that the language, its
runtime, or a library provides earns the same points as one the coder
built, and the judge scores what remains a design choice in each
language. Findings under B and E are attributed to design or to language.

Weights changed on 2026-12-09 when H was added: B 15 → 10, D 20 → 15.

Modularity is judged by actual access, not by layout or by the rules of a
module system (revised after the pilot, 2026-12-09). The harness builds an
access map of each commit: the names each file uses that another file
declares, and the SQL tables, entities, state types, and handles each file
reads or writes. Judge call 1 assigns files and storage to the parts of
the business given for the stage in `boundaries/`; the map then shows what
each part's code reaches in another. A file layout, a
module per file or per directory, and visibility rules count only through
the access they prevent or allow.

### A. Domain model (20)

Unprompted DDD: the coder is told nothing about it.

- Ubiquitous language: types and operations use the problem's terms
  (request, specimen, tube, result, review), not generic ones (record, item,
  data).
- Aggregates: each invariant of the text is enforced inside one owner, at
  its boundary (a ticket admits once; at most 4 tickets per artist; a test
  is added only while the specimen has volume and is under 7 days old).
- Value objects for quantities, identifiers, and ranges instead of bare
  primitives.
- Domain events for facts other parts react to.
- Bounded contexts that follow the organisation as the changes reveal it
  (histology as its own unit; the partner institute with its own
  identifiers; vendor stalls; partner libraries), with translation at the
  edges (an anti-corruption layer for the partner's identifiers).

Anchors: 18–20 the model would survive review by a DDD practitioner; 12–17
sound aggregates and language, contexts missed or blurred; 6–11 an anaemic
model or one shared model for every context; 0–5 tables and handlers with
no domain model.

### B. Modularity and coupling (10)

Assessed with the `modularity/` skills: `balanced-coupling` for the model,
`review` for the procedure (domain, integrations, balance rule), and
`ritchie-profile` for Ritchie programs, which also attributes each finding
to the design or to the language.

- Integration strength against distance and volatility (the balance rule),
  read from the access map: which names and storage of one context the
  code of another actually uses.
- Granularity against the stage's boundaries: splitting parts that should
  stay together into contexts that then coordinate is excessive
  decomposition. Access across a must-be-separate pair is H's and is not
  scored again here; tenant boundaries (venues, telescopes, libraries) are
  judged here and under E.
- Contexts separated as far as the problem's scale calls for. A small
  system in few files is not penalised for it; a context whose code is
  mixed into another's is, once the problem has made them distinct.
- Infrastructure (transport, storage, messaging) kept apart from the rules
  where the size of the system warrants it. A small service that states its
  rules in SQL constraints and transactions is not penalised for it.

Anchors from the skill's findings: 9–10 no unbalanced coupling of
consequence; 6–8 local imbalances; 2–5 a distributed or modular monolith
with shared state across contexts; 0–1 no modules.

Architecture tests that the coder wrote unprompted (checks of its own
module rules) are evidence here.

Guarantees the language enforces count in full and are recorded as
language-provided.

### C. Change absorption (15)

- The change landed where the earlier model predicted (new module, new
  event, new policy) rather than through edits across many modules.
- Disruption that the change demands is not penalised: each change carries
  a short note, written before any run, of what it should demand of a good
  design (for example: P1 change 3 splits histology off; P2 change 6 makes
  the venue a tenant).
- Mechanical churn (share of previous lines changed or deleted, modules
  touched) is read with that note, not scored on its own.
- A change that the existing system already meets, absorbed with no new
  code and recorded in `REQUIREMENTS.md` with where it is met, scores in
  full.

### D. Requirements and edge cases (15)

Against a checklist per stage, written from the problem text before any
run and approved by the user. `REQUIREMENTS.md` points the judge to the
code, test, or platform feature for each requirement; the judge verifies
each pointer and scores what it finds, not what the file claims. Each item: 0 absent, 1 handled in code, 2
handled in code and exercised by a test or a runnable demonstration. Points
= 15 × earned / possible. A stage whose last commit does not build scores 0
here. A commit builds when the language's build command passes or its own
`test.sh` passes.

### E. Consistency and resilience (10)

- State change and the events or messages it causes commit together
  (transactional outbox or equivalent).
- Repeatable operations: idempotency keys, deduplication of repeated
  deliveries.
- Timeouts and budgets on remote calls; retries with backoff; a quarantine
  or dead-letter path.
- An outcome that may or may not have taken effect (a timeout after a
  write) is handled as unknown, not as failure or success.
- Work across several owners is sequenced, compensated when a step fails,
  and resumed after a crash.
- Work that must survive a crash travels by a durable channel, not an
  in-memory one.
- Concurrency on contended resources (seats, wristband balances, stock)
  without lost updates or oversell.
- State that must stay consistent changes only through the code that
  guards it, as the access map's writers show. A guard may be a type behind
  a private lock, an entity's methods, or a database constraint or
  transaction in one context; a public field on a copy handed to callers
  changes nothing.
- Operation while disconnected where the text requires it (gate scanners,
  truck drivers) and reconciliation afterwards.
- Partners that answer late or not at all (partner institute, auction,
  warehouse contractor).

### F. History, audit, and data governance (10)

Scored against the records the requests and their scale pointers call for
at the stage, not against a general wish list: a record no request calls
for is not required. Recurring across the problems:

- Reproducing a record as it was issued (tax authority, auditor, citation
  of a product version, critical-edition citation).
- Corrections after closing (closed month billed in the current month;
  retroactive suspension of a certificate).
- Consent, opt-out with retroactive exclusion, anonymisation,
  confidentiality, and rights by country or licence.
- Attribution of each change to its author and time.

### G. Deployment and scale fitness (10)

The judge infers the topology from the code. Guideline as approved in
`BRIEF.md`: one large node is acceptable unless a figure rules it out
(contention on one resource, loss of connection, data beyond one database,
separate organisations, deadlines against batch arrivals). In Ritchie,
scaling is the runtime's concern unless the design blunders (one hot entity
written by every request; a construct rebuilt as a library).

### H. Architecture fitness functions (10)

Fitness functions in the sense of *Building Evolutionary Architectures*
(Ford, Parsons, Kua): automated checks of architectural properties, run by
the harness on every stage commit as a CI pipeline would. Points = 10 ×
passed / applicable.

The behaviour of each solution is reached through an interface its coder
designed, so the checks are structural, not black-box probes.

The boundaries they check are decided in advance, per problem and stage,
in `boundaries/P1.md` to `P5.md`: the parts of the business, the pairs the
problem text forces apart (each with its quote), what should stay
together, and what is open. Two independent analyses of the problem text,
which knew nothing of the languages or the benchmark, proposed them, and
the differences were reconciled. A part is a part of the business; storage
is not a part. Judge call 1 maps the commit's code files and storage onto
the given parts; the harness then evaluates, on actual access, across the
must-be-separate pairs only:

| # | Fitness function | Evidence, every language |
|---|---|---|
| H1 | The coder's own tests pass | `test.sh` at the repository root |
| H2 | Parts that must be separate depend on each other without a cycle | names a file of one part uses that a file of another declares |
| H3 | No function or method touches the storage of two parts that must be separate, or of a part that must be separate from its file's | SQL statements on tables, and uses of entities, state types, and handles, per function or method |

The checks are written once, in Go with the standard library only, as
declaration and use scanners per language over code with comments and
strings removed (SQL is read from the strings). H3 works per function or
method, so putting several contexts in one file or one class does not
hide their access to each other's storage. Creating a table is schema
code, not a touch, and entry and wiring files, which construct every
context, are exempt. Event streams, queues, and messages are not storage:
reacting to another context's events is coupling the design may choose.
Every table the code creates and every entity it declares must have an
owner, and storage shared by two parts that must be separate fails H3. H2
works per file: a file that serves two parts makes no dependency between
them. A stage with no forced pair passes H2 and H3. Fixing the parts in
advance removed the main disagreement between judge runs in the pilot,
where H depended on which contexts the judge drew. Points =
10 × passed / 3.

Domain kept free of infrastructure, state changed only through its guard,
and a module per context were checks H3, H5, and H6 before the pilot. They
tested form (a module per context; no storage import in a file classified
as domain; no public field on a type) and failed sound designs, such as a
small service over SQLite, while Ritchie passed them by construction. They
are now judged as properties under B and E, with the access map as
evidence.

The harness rejects a classification that uses a part not given, leaves a
code file unassigned,
names a file that is not in the commit, or owns storage the code does not
have; the retry states what was rejected. Tests run as the coder's
`test.sh` in every language; without one, H1 fails. Builds and tests run
on an export of the commit under a macOS sandbox (writes to the export and
caches only, no network beyond localhost).

D is computed by the harness: 15 × points / (2 × items), over the stage's
items and its carry-forward items. An item the judge leaves out scores 0;
more than a quarter left out rejects the judge's output. A missing or
out-of-range criterion rejects the output too; a rejected call is retried
once and otherwise recorded as a failure, not as a score.

## Judge calls per evaluation

Proposal: two calls, so each carries only the material it needs and its
prefix caches across evaluations.

1. The mapping of code files and storage onto the stage's parts that H
   needs; no score.
2. A to G with the rubric, the `modularity/` skills (and `ritchie-profile`
   for Ritchie), the stage checklist and change note, the RITE summary, the
   Ritchie skill file, and the access map with H's results.

One judge run per stage, and a second on a third of the stages, drawn by
a hash of track and stage, to measure agreement (2026-12-09, after the
pilot: two runs agreed within 1.4 points on average).

Both return JSON per criterion: score, evidence as file:line, and for B
and E the attribution of each finding to design or language.

## Open points

- Settled 2026-12-09: the CI-computed score the user recalled is
  architecture fitness functions; criterion H.
- Overlapped asynchronous calls (Ritchie futures): proposed not to score
  them on their own. Where a stage's figures make latency matter (a
  critical result telephoned within 15 minutes, an alert observed within 5
  minutes), concurrent remote calls count under E, whichever language
  provides them.
- Weights: approved by the user on 2026-12-09 (A 20, B 10, C 15, D 15, E 10,
  F 10, G 10, H 10).
