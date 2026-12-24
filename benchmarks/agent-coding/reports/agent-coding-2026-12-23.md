# Agent coding benchmark, 2026-12-23

This benchmark measures what it costs a coding agent to write Ritchie, which
the models do not know from training, from the teaching skill alone. The same
tasks in Go, Rust, and TypeScript give the comparison.

## Summary

- Every program in every language passes the grader.
- Ritchie checkout programs have about half as many lines as the Go programs,
  and their maintenance steps change fewer lines on every model.
- Ritchie checkout programs score 21.5 out of 22 on average, against 21.7 for
  Go, 21.6 for Rust, and 21.5 for TypeScript.
- In fault tests that run the checkout programs, all Rust and TypeScript
  programs and all Sonnet and Opus Ritchie programs pass every test. The
  Haiku Ritchie programs pass 8.6 of 10 tests on average.
- A Ritchie checkout costs more tokens than a checkout in any of the other
  languages on every model.
- The Ritchie orders program takes 5.352 s, which is faster than Rust at
  11.935 s and slower than Go at 0.393 s and TypeScript at 0.761 s. Ritchie is
  the slowest language on seven of the other eight tasks.

## Method

- **Models.** The agents are Claude Haiku at its default effort, Claude Sonnet
  at medium effort, and Claude Opus at high effort, each run as a subagent of
  Claude Code.
- **Shootout.** One session writes nine small programs. Each model has five
  sessions per language.
- **Checkout.** One agent builds a checkout program over three services and
  changes it in seven steps. Each model has five agents per language. Claude
  Opus scores each final program on eleven properties, for at most 22 points.
- **Token counts.** They exclude the floor, which is the cost of a one-line
  task. For Ritchie the floor includes reading the skill, and it uses only
  the one-line runs that read the whole main skill file.
- **Runs.** The Ritchie figures are from 2026-12-23, with Go 1.27.5 and the
  compiler at commit 6c6fa2e4. The orders figures for Rust and TypeScript are
  from 2026-12-23, with Rust 1.100.1 and Bun 1.2.20. All other Go, Rust, and
  TypeScript figures are from 2026-11-12, with Go 1.27.1, Rust 1.97.1, and
  Bun 1.2.20.

## Shootout

All 135 programs of each language pass the grader.

Tokens above the floor per session, mean of five sessions:

| Model | Go | Rust | TypeScript | Ritchie |
|---|---|---|---|---|
| Haiku | 39,546 | 48,275 | 33,060 | 45,222 |
| Sonnet | 15,236 | 18,123 | 16,164 | 17,373 |
| Opus | 15,223 | 22,658 | 17,471 | 22,862 |

Seconds per session, mean of five sessions:

| Model | Go | Rust | TypeScript | Ritchie |
|---|---|---|---|---|
| Haiku | 138 | 194 | 142 | 187 |
| Sonnet | 102 | 145 | 90 | 80 |
| Opus | 107 | 198 | 131 | 159 |

### Run time

Each program calls its task 100,000 times. Median in seconds over the 15
programs of each language:

| Task | Go | Rust | TypeScript | Ritchie |
|---|---|---|---|---|
| calc | 0.087 | 0.074 | 0.220 | 0.214 |
| graph | 0.138 | 0.159 | 0.121 | 0.240 |
| islands | 0.034 | 0.040 | 0.073 | 0.111 |
| ledger | 0.127 | 0.110 | 0.311 | 0.590 |
| people | 0.050 | 0.063 | 0.047 | 0.083 |
| scores | 0.093 | 0.093 | 0.126 | 0.181 |
| stock | 0.125 | 0.089 | 0.201 | 0.339 |
| wrap | 0.088 | 0.091 | 0.060 | 0.229 |
| orders | 0.393 | 11.935 | 0.761 | 5.352 |

### Orders server

Requests per second, median over the 15 servers of each language:

| Load | Go | Rust | TypeScript | Ritchie |
|---|---|---|---|---|
| 1 at a time | 15,811 | 10,635 | 15,741 | 10,639 |
| 16 at a time | 64,668 | 11,625 | 59,662 | 43,043 |
| 16 at a time, every fourth order failing | 64,475 | 18,814 | 56,402 | 36,364 |

Every server returned the correct response to every request, except one Rust
server, which failed one request with 16 requests at a time.

## Checkout

All agents finished the seven steps.

Judge score out of 22, mean of five agents:

| Model | Go | Rust | TypeScript | Ritchie |
|---|---|---|---|---|
| Haiku | 21.2 | 21.4 | 21.6 | 20.6 |
| Sonnet | 21.8 | 21.8 | 21.2 | 22.0 |
| Opus | 22.0 | 21.6 | 21.8 | 21.8 |

Ritchie programs lost 8 points, 7 of them in Haiku programs. Five points were
lost on the answer for a cart and on telling a queued write from a pending
one.

### Fault tests

Ten tests run each checkout program with controlled services. They cover a
normal cart, a Pricing outage, another Pricing failure, a discontinued product
reported by one service, a lost Ledger response, a slow read, a slow write, a
cart of 20 items, overlapping reads with ordered writes, and work that
continues after the result. Tests passed out of 10, mean of five programs:

| Model | Rust | TypeScript | Ritchie |
|---|---|---|---|
| Haiku | 10.0 | 10.0 | 8.6 |
| Sonnet | 10.0 | 10.0 | 10.0 |
| Opus | 10.0 | 10.0 | 10.0 |

Two Haiku programs fail tests. One makes the checkout an ordinary function,
so a call that the time budget stops raises an error that the program does
not handle, and it fails the slow-read and slow-write tests. The other sends
its Ledger writes in no fixed order, because the Ledger stub stores nothing
and the language orders only calls that can write stored state, so it fails
five tests.

### Cost and size

Tokens above the floor per agent, mean of five agents:

| Model | Go | Rust | TypeScript | Ritchie |
|---|---|---|---|---|
| Haiku | 37,697 | 44,408 | 42,798 | 46,129 |
| Sonnet | 18,960 | 16,732 | 24,175 | 54,442 |
| Opus | 29,740 | 38,246 | 36,322 | 45,531 |

Lines of code in the final program / lines changed over steps 2 to 7, mean of
five agents:

| Model | Go | Rust | TypeScript | Ritchie |
|---|---|---|---|---|
| Haiku | 176 / 398 | 183 / 379 | 176 / 388 | 91 / 191 |
| Sonnet | 175 / 337 | 144 / 262 | 122 / 250 | 101 / 197 |
| Opus | 185 / 433 | 239 / 567 | 207 / 414 | 95 / 225 |

## Changes from previous report

The table gives the change in each Ritchie figure since the report of
2026-11-15. The judge score compares the eleven properties that both reports
score. For the judge score, an increase is an improvement. For tokens and
seconds, a decrease is an improvement.

| Measure | Haiku | Sonnet | Opus |
|---|---|---|---|
| Judge score | +2.0% | +2.8% | +3.8% |
| Checkout tokens | -9.7% | +175.7% | +60.6% |
| Shootout tokens | -14.9% | -19.8% | +27.9% |
| Shootout seconds | -14.9% | -61.4% | +0.8% |

- **Run time.** The run time of the orders program fell by 49.5 percent, and
  that of the islands program fell by 86.3 percent.
- **Orders server.** With 16 requests at a time, throughput rose by 4.5
  percent for valid orders and by 18.9 percent when every fourth order fails.
  With one request at a time, it fell by 6.5 percent.
- **Time budget.** In November the budget covered everything that `main` did.
  It now applies to each service call that `main` issues, so a checkout has
  one limit only when it is a service method. Fourteen of the 15 programs make
  the checkout a service method.
- **Writes.** The language now reports a write that did not start separately
  from a write that received no response. The programs lost 2 points on this
  distinction, both in one Haiku program, against 13 in November.
- **Checkout tokens.** The Sonnet agents used 175.7 percent more tokens than in
  November, and the Opus agents 60.6 percent more. The two steps that add the
  time budget and the cart took 46.7 percent of the tokens above the floor for
  Sonnet and 50.2 percent for Opus.

## Caveats

- Each figure rests on five runs per model and language, and each judge score is
  one reading of a program.
- Apart from the orders figures for Rust and TypeScript, the comparison
  languages ran 41 days before Ritchie.
- On 2026-12-23 the Rust and TypeScript orders programs took 34.5 percent and
  20.0 percent longer than on 2026-11-12, and the machine had a load average
  of about 3 during those runs. The Go orders figures are from 2026-11-12.
- The fault tests replace the service stubs of each program and leave its
  checkout code unchanged. The TypeScript programs ran on Node 26 in these
  tests. The Go programs were not tested.
- With a Ledger stub that stores each sale, the Sonnet and Opus Ritchie
  programs again pass all ten tests, and the Haiku Ritchie programs pass 9.0
  of 10 tests on average.
- The same model family wrote the skill, the tasks, and the judge prompt.
