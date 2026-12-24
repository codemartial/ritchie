# Agent coding benchmark, 2026-11-15

This benchmark measures what it costs a coding agent to write Ritchie, which
the models do not know from training, from the teaching skill alone. The same
tasks in Go, Rust, and TypeScript give the comparison.

## Summary

- Every program in every language passes the grader.
- Ritchie checkout programs have about half as many lines as the Go programs,
  and their maintenance steps change fewer lines on every model.
- Of the four languages, a Ritchie checkout costs the most tokens on Haiku and
  the fewest on Opus.
- Ritchie checkout programs score 22.0 out of 24 on average, against 23.2 for
  Go, 22.9 for Rust, and 23.3 for TypeScript.
- Ritchie programs are the slowest on eight of the nine tasks. The orders
  program takes 10.591 s, against 0.393 s in Go.

## Method

- **Models.** The agents are Claude Haiku at its default effort, Claude Sonnet
  at medium effort, and Claude Opus at high effort, each run as a subagent of
  Claude Code.
- **Shootout.** One session writes nine small programs. Each model has five
  sessions per language.
- **Checkout.** One agent builds a checkout program over three services and
  changes it in seven steps. Each model has five agents per language. Claude
  Opus scores each final program on twelve properties, for at most 24 points.
- **Token counts.** They exclude the floor, which is the cost of a one-line
  task. For Ritchie the floor includes reading the skill.
- **Runs.** The Ritchie figures are from 2026-11-15, with the compiler at
  commit 6fe6f7cf and Go 1.27.4. The Go, Rust, and TypeScript figures are from
  2026-11-12, with Go 1.27.1, Rust 1.97.1, and Bun 1.2.20.

## Shootout

All 135 programs of each language pass the grader.

Tokens above the floor per session, mean of five sessions:

| Model | Go | Rust | TypeScript | Ritchie |
|---|---|---|---|---|
| Haiku | 39,546 | 48,275 | 33,060 | 53,128 |
| Sonnet | 15,236 | 18,123 | 16,164 | 21,657 |
| Opus | 15,223 | 22,658 | 17,471 | 17,872 |

Seconds per session, mean of five sessions:

| Model | Go | Rust | TypeScript | Ritchie |
|---|---|---|---|---|
| Haiku | 138 | 194 | 142 | 220 |
| Sonnet | 102 | 145 | 90 | 206 |
| Opus | 107 | 198 | 131 | 158 |

### Run time

Each program calls its task 100,000 times. Median in seconds over the 15
programs of each language:

| Task | Go | Rust | TypeScript | Ritchie |
|---|---|---|---|---|
| calc | 0.087 | 0.074 | 0.220 | 0.187 |
| graph | 0.138 | 0.159 | 0.121 | 0.247 |
| islands | 0.034 | 0.040 | 0.073 | 0.812 |
| ledger | 0.127 | 0.110 | 0.311 | 0.692 |
| people | 0.050 | 0.063 | 0.047 | 0.078 |
| scores | 0.093 | 0.093 | 0.126 | 0.168 |
| stock | 0.125 | 0.089 | 0.201 | 0.403 |
| wrap | 0.088 | 0.091 | 0.060 | 0.198 |
| orders | 0.393 | 8.873 | 0.634 | 10.591 |

### Orders server

Requests per second, median over the 15 servers of each language. Every
server returned the correct response to every request.

| Load | Go | Rust | TypeScript | Ritchie |
|---|---|---|---|---|
| 1 at a time | 15,811 | 11,832 | 16,477 | 11,379 |
| 16 at a time | 64,668 | 24,245 | 66,156 | 41,209 |
| 16 at a time, every fourth order failing | 64,475 | 23,612 | 61,431 | 30,592 |

## Checkout

All agents finished the seven steps.

Judge score out of 24, mean of five agents:

| Model | Go | Rust | TypeScript | Ritchie |
|---|---|---|---|---|
| Haiku | 22.6 | 22.4 | 23.2 | 21.4 |
| Sonnet | 23.0 | 22.8 | 23.0 | 22.6 |
| Opus | 24.0 | 23.4 | 23.8 | 22.0 |

Ritchie programs lost 26 of their 30 points on two properties. Thirteen
programs write the rule for a discontinued product once per call instead of
once for both calls. Thirteen points were lost on telling a write that did not
start from a write that received no response, and twelve of them come from the
language, which reports both cases with the same error.

Tokens above the floor per agent, mean of five agents:

| Model | Go | Rust | TypeScript | Ritchie |
|---|---|---|---|---|
| Haiku | 37,697 | 44,408 | 42,798 | 51,086 |
| Sonnet | 18,960 | 16,732 | 24,175 | 19,749 |
| Opus | 29,740 | 38,246 | 36,322 | 28,349 |

Lines of code in the final program / lines changed over steps 2 to 7, mean of
five agents:

| Model | Go | Rust | TypeScript | Ritchie |
|---|---|---|---|---|
| Haiku | 176 / 398 | 183 / 379 | 176 / 388 | 85 / 153 |
| Sonnet | 175 / 337 | 144 / 262 | 122 / 250 | 82 / 123 |
| Opus | 185 / 433 | 239 / 567 | 207 / 414 | 84 / 178 |

## Caveats

- Each figure rests on five runs per model and language, and each judge score is
  one reading of a program.
- The comparison languages ran three days before Ritchie.
- The same model family wrote the skill, the tasks, and the judge prompt.
