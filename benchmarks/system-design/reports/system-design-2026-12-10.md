# Ritchie, Rust and TypeScript under five changing systems

Date: 2026-12-10.

## The problems

Each problem is a business system built at a start stage and then changed five or six times, one change per coder session, adding scale, new lines of business, outside partners and separate units.

- **P1 Diagnostic laboratory.** Requests, specimens, two-level review, one report. Then 25,000 requests a day with critical results telephoned within 15 minutes, microbiology and histology, a genetics partner abroad, insurer billing, and an anonymised research feed.
- **P2 Live-event ticketing.** Hall seats sold online and at the box office, holds, exchanges, door entry. Then a per-artist limit, festival passes and wristbands, resale and season subscriptions, merchandise, cashless stalls, refunds with revenue settlement, and many venues under one customer account.
- **P3 Observatory.** Proposals, committee ranking, awards, night planning, time accounting, exclusive data access. Then a camera ten times as productive, a processing pipeline with citable versions, alert interruptions and a survey, a multi-telescope consortium, and exclusivity of derived products.
- **P4 Manuscript archive.** Cataloguing, corrections, images, reading-room booking. Then 1.2 million folio images online, volunteer transcription, critical editions, several libraries with their own rules and a shared identity register, exhibition loans with a confidential restitution record, and machine transcription.
- **P5 Farmers' cooperative.** Milk collection, testing, quality-adjusted pay, a store on credit. Then a merger to 9,000 farms with offline collection, fruit and grain, a cheese factory and packing house run as businesses, loans and insurance across produce, and audit-grade evidence for shipments and subsidies.

## How a stage is scored

Coders are headless Claude Code sessions, one per stage, three replicas per problem, language and model; Ritchie coders receive the Ritchie skill in their system prompt. An Opus judge scores the last commit of every stage from the code, the diff, the stage's checklist and a map of what each part of the code reaches in another.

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

Ritchie scores highest on both models: 60.4 on Sonnet and 66.6 on Opus, against 55.3 and 59.9 for Rust and 56.7 and 61.7 for TypeScript. 

While it costs 27-40% more in a model-wise comparison, Ritchie delivers Opus-level quality with Sonnet at ~ 40% of the cost compared with Rust or TypeScript and it also delivers the highest quality scores achieved.

| Problem | Ritchie | Rust | TypeScript |
|---|--:|--:|--:|
| P1 Laboratory | 62.5 → 66.3 | 51.0 → 54.5 | 51.6 → 60.8 |
| P2 Ticketing | 61.8 → 65.5 | 60.2 → 62.5 | 65.2 → 62.6 |
| P3 Observatory | 57.8 → 66.7 | 52.4 → 61.7 | 52.3 → 60.1 |
| P4 Archive | 62.0 → 69.3 | 61.6 → 63.4 | 67.0 → 65.7 |
| P5 Cooperative | 58.1 → 64.9 | 51.4 → 57.3 | 47.3 → 59.5 |
| **All** | **60.4 → 66.6** | **55.3 → 59.9** | **56.7 → 61.7** |
| Stages built | 93/96 → 94/96 | 96/96 → 96/96 | 90/96 → 96/96 |
| Coder cost | $38 → $121 | $27 → $95 | $29 → $94 |

Each cell reads Sonnet → Opus: the mean stage score of three replicas, out of 100. Coder cost is the list price of all coder sessions.

![Candlestick chart of the nine criteria for Sonnet coders](system-design-2026-12-10-criteria-sonnet.svg)

![Candlestick chart of the nine criteria for Opus coders](system-design-2026-12-10-criteria-opus.svg)

*Percent of each criterion's maximum. Line: range over 15 problem replicas; bar: middle half; tick: mean.*

On Opus, Ritchie leads every problem by 2.9 to 5.5 points. On Sonnet it leads P1, P3 and P5; TypeScript leads P2 and P4.

Ritchie leads on what a runtime can give: on Opus it is 12 points ahead in consistency and resilience (E), 22 in deployment and scale (G) and 25 in runtime guarantees (I). Domain model, modularity and change stay within 5 points; on Sonnet, Ritchie trails modularity (B) and change (C) by 2 to 4, inside the spread between replicas.

Ritchie trails in fitness checks (H) and requirements (D) on both models. Its programs leave out more checklist items, 9% against 5 to 6% on Opus, concentrated in records of who changed what and when, which change streams keep and its coders rarely use. In nearly every stage where a problem requires decoupling between systems, some Ritchie service still touches the records of both, which fails H3.

![Candlestick chart of mean scores per problem for Sonnet coders](system-design-2026-12-10-problems-sonnet.svg)

![Candlestick chart of mean scores per problem for Opus coders](system-design-2026-12-10-problems-opus.svg)

*Line: range of three replicas; bar: middle half; tick: mean.*

![Mean score against coder cost per stage](system-design-2026-12-10-cost-score.svg)

A Ritchie coder costs $0.40 a stage on Sonnet and $1.26 on Opus, against $0.28 to $0.30 and $0.98 for Rust and TypeScript. Ritchie on Sonnet scores 0.5 points above Rust on Opus and 1.3 below TypeScript on Opus.

Mean own source and runtime dependencies per stage, in kB, tests excluded, Sonnet → Opus:

| Problem | Ritchie source | Rust source | TypeScript source | Ritchie deps | Rust deps | TypeScript deps |
|---|--:|--:|--:|--:|--:|--:|
| P1 | 27 → 49 | 34 → 63 | 27 → 64 | 0 → 0 | 0 → 333 | 0 → 0 |
| P2 | 39 → 53 | 43 → 63 | 44 → 61 | 0 → 0 | 3,738 → 4,835 | 0 → 0 |
| P3 | 26 → 44 | 25 → 69 | 21 → 50 | 0 → 0 | 1,428 → 4,793 | 0 → 0 |
| P4 | 43 → 74 | 68 → 109 | 71 → 85 | 0 → 0 | 45,355 → 28,062 | 2,299 → 2,299 |
| P5 | 26 → 39 | 34 → 67 | 29 → 62 | 0 → 0 | 0 → 0 | 0 → 0 |
| **All** | 32 → 52 | 41 → 75 | 38 → 64 | 0 → 0 | 10,104 → 7,604 | 460 → 460 |

Ritchie programs are the smallest: 32 and 52 kB a stage, against 40 and 75 kB for Rust and 39 and 64 kB for TypeScript. Only Rust and TypeScript programs have dependencies, mostly image libraries in P4.

## Conclusion

Ritchie's advantage is its runtime. Durable records, transactions, ordered and retried events, timers that survive a restart and idempotent calls are the default path of the language, which coders in the other languages leave out.

**NOTE: Most Rust and TypeScript programs do not use persistence.** By the last stage the problems had stated clear scale and persistence requirements, like 25,000 requests a day, seven years of sales to reproduce and payment statements an auditor can demand. Even with Opus, out of 30 programs in those languages, 12 skipped durability entirely, and only 2 were durable. A candidate who did this in a design interview would fail. Every working Ritchie program used durability. Its coders also had the option to choose in-memory dictionaries so we ran a separate probe to test whether the skill was biasing them. We found that they correctly kept algorithmic state in dictionaries and moved to entities only when a task described an organisation's records, which means that easy access to durability helped in making the right choice.

### Takeaways:

- Agents take the default path. Consistency, deployment and guarantees are the weakest criteria of Rust and TypeScript. A stack that provides the right semantics by default would recover most of these.
- Opus raises every language by 4.6 to 6.2 points at more than three times the coder cost.

For Ritchie, the design gaps are covered by constructs that it already has. Skill improvement and model training can close those gaps.
