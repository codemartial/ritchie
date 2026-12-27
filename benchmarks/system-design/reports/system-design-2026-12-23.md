# Ritchie, Rust and TypeScript under five changing systems

Date: 2026-12-23.

Coding agents built five business systems in each language and then changed them five or six times. Ritchie scored highest with both Sonnet and Opus.

## The problems

Each problem is a business system built at a start stage and then changed five or six times, one change per coder session, adding scale, new lines of business, outside partners and separate units.

- **P1 Diagnostic laboratory.** A laboratory takes test requests from clinicians, tracks specimens and reports reviewed results. It grows from 400 requests a day in one hospital to 25,000 across a region, adding tests that take weeks, insurer billing and anonymised research data.
- **P2 Live-event ticketing.** A concert hall sells numbered seats, holds them until payment and scans tickets at entry. It grows from 1,800 seats to 90,000 buyers in five minutes, a festival with 40,000 visitors a day, ticket resale and 25 other venues.
- **P3 Observatory.** An observatory ranks proposals, plans each night and gives astronomers exclusive access to their exposures for 12 months. It grows from 200 exposures a night to 2,000, adding alerts to observe within 5 minutes, two partner telescopes and 20,000 archive users.
- **P4 Manuscript archive.** A library catalogues 4,000 medieval manuscripts and books them for scholars to consult. It grows to 1.2 million images online, 6,000 volunteer transcribers, citable editions, 14 partner institutions in 6 countries and 200,000 machine-transcribed folios a week.
- **P5 Farmers' cooperative.** A dairy cooperative collects and tests its members' milk and pays each farmer monthly by volume and quality. It grows from 300 farms to 9,000 with two collections a day, adding fruit and grain, loans, insurance, and recalls traced to farms within 4 hours.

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

### Scores by problem

| Problem | Ritchie | Ritchieᵅ | Rust | TypeScript |
|---|--:|--:|--:|--:|
| P1 Laboratory | 63.7 / 68.3 | 62.5 / 66.3 | 51.0 / 54.5 | 51.6 / 60.8 |
| P2 Ticketing | 65.1 / 67.2 | 63.1 / 65.5 | 60.2 / 62.5 | 65.2 / 62.6 |
| P3 Observatory | 61.1 / 67.1 | 57.8 / 66.7 | 52.4 / 61.7 | 52.3 / 60.1 |
| P4 Archive | 64.7 / 69.1 | 62.0 / 69.3 | 61.6 / 63.4 | 67.0 / 65.7 |
| P5 Cooperative | 56.9 / 64.1 | 58.1 / 64.9 | 51.4 / 57.3 | 50.1 / 59.5 |
| **All** | **62.3 / 67.2** | **60.7 / 66.6** | **55.3 / 59.9** | **57.2 / 61.7** |
| Stages built, of 96 | 96 / 96 | 96 / 94 | 96 / 96 | 96 / 96 |
| Coder cost | $43 / $133 | $38 / $121 | $27 / $93 | $27 / $93 |

Each cell reads Sonnet / Opus: the mean stage score of three replicas, out of 100. Coder cost is the list price of all coder sessions.

On Opus, Ritchie leads Rust and TypeScript on every problem, by 3.4 to 7.5 points. On Sonnet, it leads P1, P3 and P5, and trails TypeScript on P2 and P4.

![Dot chart of mean scores per problem for Sonnet coders](system-design-2026-12-23-problems-sonnet.svg)

![Dot chart of mean scores per problem for Opus coders](system-design-2026-12-23-problems-opus.svg)

### Scores by criterion

![Dot chart of the nine criteria for Sonnet coders](system-design-2026-12-23-criteria-sonnet.svg)

![Dot chart of the nine criteria for Opus coders](system-design-2026-12-23-criteria-opus.svg)

*Percent of each criterion's maximum, mean over 15 problem replicas.*

Ritchie's lead is built on its domain modelling and runtime guarantees. On Sonnet it is 11 points ahead in consistency and resilience (E), 19 in deployment and scale (G) and 13 in runtime guarantees (I). Opus coders stretch the advantage to 15, 23 and 22 points respectively, demonstrating that more skilful coding can extract greater value from Ritchie compared to other languages.

Ritchie trails TypeScript in fitness checks (H) on both models, and both languages in requirements (D) on Opus. Part of the requirements gap is in keeping history: Ritchie programs on Opus miss 11% of the checklist items about time, such as recording who changed a record and when, against 7% for Rust and 6% for TypeScript. Ritchie has a construct for this, the change stream, which delivers every version of a record. However, only one of the 15 Ritchie programs on Opus used it. In 34 of 96 stages on Opus, against 25 for Rust and 20 for TypeScript, some Ritchie service still touches the records of parts that must be separate, which fails H3.

### Variation between runs

![Scores of the 15 runs of each model and language, with their standard deviation](system-design-2026-12-23-variance.svg)

*Each dot is one run, which is one replica of one problem. The line marks the mean, and the band covers one standard deviation on either side of it.*

TypeScript varies the most and Ritchie the least. With both models pooled, the standard deviation is 5.8 points for TypeScript, 4.4 for Rust and 2.9 for Ritchie, so the score of a TypeScript program is about **twice as uncertain** as that of a Ritchie program. The factor lies between 1.6 and 3.0 when any one problem is left out. On Opus alone, Rust varies the most, at 3.6 points against 2.1 for Ritchie.

Most of the difference comes from the problem, because repeated runs of the same problem have a standard deviation of only 1.6 to 1.7 points in all three languages. TypeScript on Sonnet, for example, scores 67.0 on the archive but 50.1 on the cooperative.

### Cost

![Mean score against coder cost per stage, with the Pareto frontier](system-design-2026-12-23-cost.svg)

*The dashed line is a straight-line fit to the six results on the Pareto frontier, which are those that no other result beats on both score and cost.*

A Ritchie coder costs $0.45 a stage on Sonnet and $1.39 on Opus, against $0.28 and $0.97 for Rust and TypeScript. Ritchie on Sonnet scores 2.4 points above Rust on Opus and 0.6 above TypeScript on Opus. Rust and TypeScript on Opus are not on the frontier, because Ritchie on Sonnet scores higher at less than half their cost.

### Code size and dependencies

Mean own source and runtime dependencies per stage, tests excluded, Sonnet / Opus:

| Problem | Ritchie source | Rust source | TypeScript source | Ritchie deps | Rust deps | TypeScript deps |
|---|--:|--:|--:|--:|--:|--:|
| P1 | 34kB / 42kB | 34kB / 63kB | 27kB / 64kB | 0 / 0 | 0 / 0.3MB | 0 / 0 |
| P2 | 45kB / 59kB | 43kB / 63kB | 44kB / 61kB | 0 / 0 | 3.7MB / 4.8MB | 0 / 0 |
| P3 | 30kB / 45kB | 25kB / 69kB | 21kB / 50kB | 0 / 0 | 1.4MB / 4.8MB | 0 / 0 |
| P4 | 52kB / 70kB | 68kB / 0.1MB | 71kB / 85kB | 0 / 0 | 45MB / 28MB | 2.3MB / 2.3MB |
| P5 | 22kB / 50kB | 34kB / 67kB | 29kB / 62kB | 0 / 0 | 0 / 0 | 0 / 0 |
| **All** | 36kB / 53kB | 41kB / 75kB | 38kB / 64kB | 0 / 0 | 10MB / 7.6MB | 0.5MB / 0.5MB |

Ritchie programs are 36kB and 53kB a stage, against 41kB and 75kB for Rust and 38kB and 64kB for TypeScript. Rust and TypeScript programs have dependencies, mostly in P4.

## Conclusion

Ritchie's advantage is its runtime. Durable records, transactions, ordered events and timers that survive a restart are the default path of the language, which coders in the other languages leave out.

**NOTE: Most Rust and TypeScript programs do not use persistence.** By the last stage the problems had stated clear scale and persistence requirements, like 25,000 requests a day, seven years of sales to reproduce and payment statements an auditor can demand. Even with Opus, out of 30 programs in those languages, 12 skipped durability entirely, and only 2 were durable. A candidate who did this in a design interview would fail. Every working Ritchie program used durability. Its coders also had the option to choose in-memory dictionaries so we ran a separate probe to test whether the skill was biasing them. We found that they correctly kept algorithmic state in dictionaries and moved to entities only when a task described an organisation's records, which means that easy access to durability helped in making the right choice.

### Takeaways:

- Agents take the default path. Consistency, deployment and guarantees are the weakest criteria of Rust and TypeScript. A stack that provides the right semantics by default would recover most of these.
- Opus raises every language by 4.5 to 4.9 points at 3.1 to 3.5 times the coder cost.

For Ritchie, the design gaps are covered by constructs that it already has. Skill improvement and model training can close those gaps.

The [benchmark files are on GitHub](https://github.com/codemartial/ritchie/tree/main/benchmarks/system-design).
