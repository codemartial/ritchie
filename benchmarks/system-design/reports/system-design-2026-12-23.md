# Ritchie, Rust and TypeScript under five changing systems

Date: 2026-12-23.

## The problems

Each problem is a business system built at a start stage and then changed five or six times, one change per coder session, adding scale, new lines of business, outside partners and separate units.

- **P1 Diagnostic laboratory.** Requests, specimens, two-level review, one report. Then 25,000 requests a day with critical results telephoned within 15 minutes, microbiology and histology, a genetics partner abroad, insurer billing, and an anonymised research feed.
- **P2 Live-event ticketing.** Hall seats sold online and at the box office, holds, exchanges, door entry. Then a per-artist limit, festival passes and wristbands, resale and season subscriptions, merchandise, cashless stalls, refunds with revenue settlement, and many venues under one customer account.
- **P3 Observatory.** Proposals, committee ranking, awards, night planning, time accounting, exclusive data access. Then a camera ten times as productive, a processing pipeline with citable versions, alert interruptions and a survey, a multi-telescope consortium, and exclusivity of derived products.
- **P4 Manuscript archive.** Cataloguing, corrections, images, reading-room booking. Then 1.2 million folio images online, volunteer transcription, critical editions, several libraries with their own rules and a shared identity register, exhibition loans with a confidential restitution record, and machine transcription.
- **P5 Farmers' cooperative.** Milk collection, testing, quality-adjusted pay, a store on credit. Then a merger to 9,000 farms with offline collection, fruit and grain, a cheese factory and packing house run as businesses, loans and insurance across produce, and audit-grade evidence for shipments and subsidies.

## How a stage is scored

Coders are headless Claude Code sessions on Sonnet 5.5 and Opus 5.5, one per stage, three replicas per problem, language and model; Ritchie coders receive the Ritchie skill in their system prompt. Ritchie&#x1D45; is an earlier compiler and skill, whose runtime also retried failed events and kept receipts of calls. An Opus 5.5 judge scores the last commit of every stage from the code, the diff, the stage's checklist and a map of what each part of the code reaches in another.

| Criterion | Points |
|---|--:|
| A Domain model | 20 |
| B Modularity and coupling | 10 |
| C Change absorption | 15 |
| D Requirements and edge cases | 15 |
| E Consistency and resilience | 10 |
| F History, audit and data governance | 10 |
| G Deployment and scale fitness | 10 |
| H Architecture fitness checks | 10 |
| I Runtime guarantees | 10 |

I is the share of 15 runtime guarantees the program provides where the stage's text calls for them, such as durable state, atomic operations, no lost updates, retried asynchronous work and unique business keys; a partial one counts half. What a language or library provides earns the same points as what the coder built. Totals are scaled to 100.

## Results

Ritchie scores highest on both models: 62.3 on Sonnet and 67.2 on Opus, against 55.3 and 59.9 for Rust and 57.2 and 61.7 for TypeScript.

While it costs 43-62% more in a model-wise comparison, Ritchie delivers Opus-level quality with Sonnet at about half the cost of Rust or TypeScript on Opus, and it also delivers the highest quality scores achieved.

| Problem | Ritchie | Ritchieᵅ | Rust | TypeScript |
|---|--:|--:|--:|--:|
| P1 Laboratory | 63.7 → 68.3 | 62.5 → 66.3 | 51.0 → 54.5 | 51.6 → 60.8 |
| P2 Ticketing | 65.1 → 67.2 | 63.1 → 65.5 | 60.2 → 62.5 | 65.2 → 62.6 |
| P3 Observatory | 61.1 → 67.1 | 57.8 → 66.7 | 52.4 → 61.7 | 52.3 → 60.1 |
| P4 Archive | 64.7 → 69.1 | 62.0 → 69.3 | 61.6 → 63.4 | 67.0 → 65.7 |
| P5 Cooperative | 56.9 → 64.1 | 58.1 → 64.9 | 51.4 → 57.3 | 50.1 → 59.5 |
| **All** | **62.3 → 67.2** | **60.7 → 66.6** | **55.3 → 59.9** | **57.2 → 61.7** |
| Stages built | 96/96 → 96/96 | 96/96 → 94/96 | 96/96 → 96/96 | 96/96 → 96/96 |
| Coder cost | $43 → $133 | $38 → $121 | $27 → $93 | $27 → $93 |

Each cell reads Sonnet → Opus: the mean stage score of three replicas, out of 100. Coder cost is the list price of all coder sessions.

![Dot chart of the nine criteria for Sonnet coders](system-design-2026-12-23-criteria-sonnet.svg)

![Dot chart of the nine criteria for Opus coders](system-design-2026-12-23-criteria-opus.svg)

*Percent of each criterion's maximum, mean over 15 problem replicas.*

On Opus, Ritchie leads Rust and TypeScript on every problem, by 3.4 to 7.5 points. On Sonnet, it leads P1, P3 and P5, and trails TypeScript on P2 and P4.

Ritchie leads on what a runtime can give: on Sonnet it is 11 points ahead in consistency and resilience (E), 19 in deployment and scale (G) and 13 in runtime guarantees (I), and on Opus 15, 23 and 22. Domain model, modularity and change stay within 7 points.

Ritchie trails TypeScript in fitness checks (H) on both models, and both languages in requirements (D) on Opus. There its programs leave out more checklist items on what was true or recorded when, 11% against 7 to 8%; change streams deliver every version of a record, and one of its 15 programs used them. In 34 of 96 stages on Opus, against 25 for Rust and 20 for TypeScript, some Ritchie service still touches the records of parts that must be separate, which fails H3.

![Dot chart of mean scores per problem for Sonnet coders](system-design-2026-12-23-problems-sonnet.svg)

![Dot chart of mean scores per problem for Opus coders](system-design-2026-12-23-problems-opus.svg)

![Mean score against coder cost per stage](system-design-2026-12-23-cost.svg)

A Ritchie coder costs $0.45 a stage on Sonnet and $1.39 on Opus, against $0.28 and $0.97 for Rust and TypeScript. Ritchie on Sonnet scores 2.4 points above Rust on Opus and 0.6 above TypeScript on Opus.

Mean own source and runtime dependencies per stage, in kB, tests excluded, Sonnet → Opus:

| Problem | Ritchie source | Ritchieᵅ source | Rust source | TypeScript source | Ritchie deps | Ritchieᵅ deps | Rust deps | TypeScript deps |
|---|--:|--:|--:|--:|--:|--:|--:|--:|
| P1 | 34 → 42 | 27 → 49 | 34 → 63 | 27 → 64 | 0 → 0 | 0 → 0 | 0 → 333 | 0 → 0 |
| P2 | 45 → 59 | 39 → 53 | 43 → 63 | 44 → 61 | 0 → 0 | 0 → 0 | 3,738 → 4,835 | 0 → 0 |
| P3 | 30 → 45 | 26 → 44 | 25 → 69 | 21 → 50 | 0 → 0 | 0 → 0 | 1,428 → 4,793 | 0 → 0 |
| P4 | 52 → 70 | 43 → 74 | 68 → 109 | 71 → 85 | 0 → 0 | 0 → 0 | 45,355 → 28,062 | 2,299 → 2,299 |
| P5 | 22 → 50 | 26 → 39 | 34 → 67 | 29 → 62 | 0 → 0 | 0 → 0 | 0 → 0 | 0 → 0 |
| **All** | 36 → 53 | 32 → 52 | 41 → 75 | 38 → 64 | 0 → 0 | 0 → 0 | 10,104 → 7,604 | 460 → 460 |

Ritchie programs are 36 and 53 kB a stage, against 41 and 75 kB for Rust and 38 and 64 kB for TypeScript. Only Rust and TypeScript programs have dependencies, mostly image libraries in P4.

## Conclusion

Ritchie's advantage is its runtime. Durable records, transactions, ordered events and timers that survive a restart are the default path of the language, which coders in the other languages leave out.

**NOTE: Most Rust and TypeScript programs do not use persistence.** By the last stage the problems had stated clear scale and persistence requirements, like 25,000 requests a day, seven years of sales to reproduce and payment statements an auditor can demand. Even with Opus, out of 30 programs in those languages, 12 skipped durability entirely, and only 2 were durable. A candidate who did this in a design interview would fail. Every working Ritchie program used durability. Its coders also had the option to choose in-memory dictionaries so we ran a separate probe to test whether the skill was biasing them. We found that they correctly kept algorithmic state in dictionaries and moved to entities only when a task described an organisation's records, which means that easy access to durability helped in making the right choice.

### Takeaways:

- Agents take the default path. Consistency, deployment and guarantees are the weakest criteria of Rust and TypeScript. A stack that provides the right semantics by default would recover most of these.
- Opus raises every language by 4.5 to 5.9 points at 3.1 to 3.5 times the coder cost.

For Ritchie, the design gaps are covered by constructs that it already has. Skill improvement and model training can close those gaps.
