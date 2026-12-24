# Agent coding benchmark

This benchmark measures what it costs a coding agent to write Ritchie from
the skill file alone, against Go, Rust, and TypeScript, which the models know
from training. Cost is measured in tokens above a per-language floor, in
compile-or-run attempts, in lines of code, and in lines changed per
maintenance step. The benchmark also measures the programs: the run time of
each shootout program and the latency and throughput of the orders server. A
Claude Code session runs the benchmark by launching each agent as a subagent
with the Agent tool, sending checkout steps with SendMessage, and recording
the figures of each completion notice with the scripts below.

## Contents

| Path | Content |
|---|---|
| `tasks/` | `hello.md`, the floor task, `rules.md`, the rules that every shootout task follows, and the nine shootout tasks |
| `expected/` | the exact expected output of each shootout task, ending in its checksum line |
| `grade/` | `checks.tsv`, the expected answers that a program must not contain literally, and `probes.tsv`, the requests sent to the orders server with their expected answers, among them orders that fail on their first, middle, or last line, on two lines, and an order with a repeated sku |
| `ref/shootout/` | reference solutions in the layout of a session: all nine tasks in Go and Ritchie, and the orders task in Rust and TypeScript |
| `ref/checkout/` | Ritchie reference solutions of the checkout after step 6 (`sequential.ri`) and after step 7 (`checkout.ri`), which starts the reads of every line in one loop before it uses them in a second loop |
| `checkout/steps/` | the seven checkout steps |
| `checkout/rubric.md`, `checkout/judge-prompt.md` | the eleven-property rubric and the judge's instructions |
| `prompts/` | the launch prompts per language and kind, the step messages, the reply to a question, and the judge launch |
| `vendor/` | the Cargo package and lock file that fix the vendored crates of the Rust sessions |
| `scripts/` | setup, prompt rendering, recording, grading, timing, load testing, and summaries |
| `scripts/loadclient/` | the load client of the orders server, a Go program that uses only the standard library |
| `reports/` | the published reports, one per run, named `agent-coding-YYYY-MM-DD.md` after the day of the run |

## Shootout rules

`tasks/rules.md` holds the rules in one text for all four languages. Each
program computes its task in a function `solve` that returns the output
text, which is the task's lines joined with `"\n"` and no line feed after
the last line. The main function calls `solve` 100,000 times, adds the byte
length of each result to a running total, and then writes the last result
followed by the line `checksum N`. N is therefore 100,000 times the byte
length of the output text, and each file of `expected/` ends with that line.

The orders program keeps running after its checksum line and serves
`Orders.total` as `POST /solution/Orders/total` on 127.0.0.1:7824. The
request carries `Content-Type: application/json` and the body
`{"skus": [...], "qtys": [...]}`, the answer to a totalled order has status
200 and the total as a JSON number, and the answer to a failed order has a
status from 400 to 599. A Ritchie program serves through
`rcrun --serve`, which derives the route from the file name `solution.ri`
and the service and method names. Go and TypeScript programs use their
standard library or runtime built-ins, and a Rust program may use tiny_http
0.12.

The port rule is that a Go, Rust, or TypeScript orders program listens on
the port that the environment variable `ORDERS_PORT` gives, and on 7824
when `ORDERS_PORT` is unset. A Ritchie orders program takes its port from
the run command instead: `rcrun --serve` serves on 7824, and
`rcrun --serve=PORT` serves on `PORT`. The task text names only 7824, and
each prompt states its language's rule. `prompt.sh` gives each shootout
session the port 7900 + 30 L + 10 M + RUN - 1, where L is 0, 1, 2, or 3 for
`go`, `rust`, `ts`, or `ritchie`, M is 0, 1, or 2 for `haiku`, `sonnet`, or
`opus`, and RUN is from 1 to 10. Its prompt tells the agent to test its
server on that port, with `ORDERS_PORT` set to it or with
`rcrun --serve=PORT`, so the ports of two sessions differ and Ritchie
sessions run at the same time as the others. The scripts of `scripts/lib.sh`
run every program with `ORDERS_PORT` unset and every Ritchie orders program
with `rcrun --serve`, on port 7824.

Every program writes its output to standard output. A Ritchie program
writes it with `print`, and `log` and error reports go to standard error,
which the grader does not read.

Ritchie programs run with `RITCHIE_ENTRY_BUDGET_MS=120000`, which
`scripts/lib.sh` sets and the Ritchie prompt states. The orders task makes
about 1.6 million service calls in its 100,000 calls of `solve`, and they
take about 11 s with the reference solution. The budget limits each service
call that `main` issues and is 2000 ms by default.

## Session layout

One shootout session per language, model, and run receives all nine tasks
at once and works in `WORK/MODEL/shootout/LANG/rRUN`, with one directory per
task:

| Language | Program of task `TASK` | Build | Run |
|---|---|---|---|
| Ritchie | `TASK/solution.ri` | `rcc solution.ri`, with `--debug` only when the build without it is rejected with `error.catalog-construction` | `./solution`, or `rcrun solution.run` for a program with services; `rcrun --serve solution.run` for orders |
| Go | `TASK/solution.go` | `go build -o solution.bin solution.go` | `./solution.bin` |
| Rust | `TASK/Cargo.toml`, `TASK/src/main.rs`, package `solution` | `CARGO_HOME=WORK/cargo/home cargo build --release --offline` | `./target/release/solution` |
| TypeScript | `TASK/solution.ts` | none | `bun run solution.ts` |

The grader, the timing script, and the load script build and run every
program in its task directory as the table gives, through the functions of
`scripts/lib.sh`.

## Requirements

- Go 1.27, rustc and Cargo, Bun, perl, curl, and nc on PATH.
- `rcc` and `rcrun` on PATH, installed from the commit under test with
  `go -C src run ./cmd/ritchie-build --prefix PREFIX` from the repository
  root, with `PREFIX/bin` on PATH. The skill gives agents the absolute path of `rcrun`, and agents call `rcc` by
  its command name.
- Network access to crates.io the first time `setup.sh` prepares a work
  directory.
- A Claude Code session whose Agent tool offers the `haiku`, `sonnet`, and
  `opus` models.
- A work directory outside the repository, so that no agent finds the
  compiler, the reference, or this harness next to its workspace. The
  session's scratchpad directory serves.
- No other process listening on 127.0.0.1:7824 while grading, timing, or
  load testing runs, and none on 7824 or on 7900 to 8019 while shootout
  sessions run. The prompts tell agents to stop every server they start.
- Allow rules `Bash(kill *)` and `Bash(pkill *)` in
  `.claude/settings.local.json` of the repository, so that session agents
  can stop the servers they start. Agents whose `pkill` is still refused
  stop their servers by process ID.

## Running a full benchmark

A request to rerun the benchmark means the whole procedure below with five
shootout sessions and five checkout agents for each model and language, two
floor runs for each model and language, the models and efforts of
procedure step 2, and every judgment made on the same day as the checkout
it judges. The session that receives the request does steps 1, 6, 7 and 10
itself and gives steps 3, 4, 5, 8 and 9 to two coordinator subagents that
share one `WORK`, so that its own context holds only their reports:

| Lane | Work | Agents active at once |
|---|---|---|
| Floor and shootouts | the 24 floor runs and the 60 shootout sessions of all four languages, each session on its own orders port | 10 |
| Checkout | the 60 checkout agents through step 7, then steps 8 and 9 | 6, and 12 once the shootout lane has finished |

The session runs at most 20 subagents at a time, coordinators included.
Grading, timing, and load testing start only after the shootout lane has
finished, because they use port 7824.

The checkout coordinator tracks each step from the agent's transcript and
not from completion notices. The reply of an agent that SendMessage resumed,
and its completion notice, reach the main session and not the coordinator
that sent the step, so the main session neither relays them nor answers
them. After sending a step, the coordinator starts a background command that
waits until the last line of the agent's transcript, the `output_file` of
its launch, is an assistant message with `stop_reason` `end_turn` that is
newer than the send. The exit of that command resumes the coordinator. The
reply is the text of that message, the tokens are the context size of the
agent's last assistant message, the tools are the `tool_use` blocks since
the send, and the duration runs from the send to the end of the reply:

```sh
jq -s '[.[]|select(.type=="assistant")|.message.usage]|last
  |(.input_tokens+.cache_creation_input_tokens+.cache_read_input_tokens+.output_tokens)' FILE
```

On a checked run this context size was within 0.2 percent of the token
figure of the completion notice. Each row logged from a transcript carries
the note "figures from transcript". A coordinator sends a step only after
the reply to the previous step is logged, so no agent receives two steps in
one turn.

An agent that refuses a relayed step receives `prompts/question.txt` and
the step again. When it refuses a second time, the coordinator moves its
workspace to `WORK/refused/` and its rows of `agents.tsv` and `steps.tsv` to
`WORK/refused/rows.tsv`, launches a fresh agent for the same model,
language, and run, and lists the replacement in its report. Directories
that agents create outside their workspaces stay out of the run directories
given to `verify.sh` and `measure.sh`, and the coordinators stop by process
ID only the servers that run from a workspace in `WORK`.

When all lanes have finished, the session archives `WORK` outside the
repository without Cargo `target/` directories,
`solution.run` bundles, or compiled binaries, and compresses error logs
larger than 2 MB. The report is written from that archive alone, by an agent
that reads the data files and runs no program, and is saved as
`reports/agent-coding-YYYY-MM-DD.md` with the date of the run.

## Procedure

Every script takes the work directory `WORK` as its first argument, except
`snap.sh`, `verify.sh`, and `measure.sh`, which take run directories, and
`grade.sh`, `time.sh`, and `load.sh`, which take a language and a task
directory.

1. Prepare the work directory:

   ```sh
   benchmarks/agent-coding/scripts/setup.sh "$WORK"
   ```

   The skill is `skill/SKILL.md` of the repository unless a second
   argument names another file. Setup copies the tasks, steps, and judge
   files into `WORK`, writes the skill to `WORK/skill/ritchie/SKILL.md` with
   the installed `rcrun` in its run command, creates the record tables, and
   writes the toolchain versions, the compiler commit, and the vendored
   crates to `WORK/versions.txt`. It also prepares `WORK/cargo`. With
   `WORK/cargo/home` as `CARGO_HOME`, it downloads the crates of
   `vendor/Cargo.lock` into `WORK/cargo/vendor` with `cargo vendor --locked`,
   which checks each crate against the checksum in the lock file. It then
   writes `WORK/cargo/home/config.toml`, which replaces crates.io with that
   directory and sets Cargo offline, and checks that tiny_http builds
   offline. `~/.cargo` is not used. The vendored crates are these:

   | Crate | Version | License |
   |---|---|---|
   | tiny_http | 0.12.0 | MIT OR Apache-2.0 |
   | ascii | 1.1.0 | Apache-2.0 OR MIT |
   | chunked_transfer | 1.5.0 | MIT OR Apache-2.0 |
   | httpdate | 1.0.3 | MIT OR Apache-2.0 |
   | log | 0.4.35 | MIT OR Apache-2.0 |

2. Launch every agent with the Agent tool, `subagent_type`
   `general-purpose`, and the model and effort of its row:

   | Row | `model` | `effort` |
   |---|---|---|
   | Haiku | `haiku` | omitted |
   | Sonnet | `sonnet` | `medium` |
   | Opus | `opus` | `high` |
   | Judge | `opus` | omitted |

   The prompt of each launch is the output of `prompt.sh`. The session runs
   at most 20 subagents at a time, so launches go out in batches of up to
   20.

3. Measure the floor with two runs per model and language, and record each
   run with the `total_tokens`, `tool_uses`, and `duration_ms` of its
   completion notice and the attempt count and sentence of its reply:

   ```sh
   scripts/prompt.sh "$WORK" floor LANG MODEL RUN
   scripts/record.sh "$WORK" AGENT MODEL LANG floor rRUN TOKENS TOOLS MS ATTEMPTS "NOTE"
   ```

4. Run the shootout with five sessions per language and model. Each session
   receives all nine tasks and replies with one line per task, `TASK pass N`
   or `TASK fail N`, where N is its count of compile or run attempts for the
   task, and a final sentence on what made the work harder. Record each
   session with the figures of its completion notice and its reply on
   standard input:

   ```sh
   scripts/prompt.sh "$WORK" shootout LANG MODEL RUN
   scripts/record.sh "$WORK" AGENT MODEL LANG shootout rRUN TOKENS TOOLS MS <<'EOF'
   REPLY
   EOF
   ```

   The task lines go to `WORK/claims.tsv`, and the session's tokens, tool
   uses, duration, total attempts, and sentence go to `WORK/tokens.tsv`.
   Shootout sessions of every language run at the same time, each on its
   own orders port.

5. Run the checkout with five agents per language and model. Launch each
   agent with step 1 and record it as a checkout agent:

   ```sh
   scripts/prompt.sh "$WORK" checkout LANG MODEL RUN
   scripts/record.sh "$WORK" AGENT MODEL LANG multi rRUN
   ```

   After each reply, log the step, which also snapshots the program, then
   send the next step to the same agent with SendMessage:

   ```sh
   scripts/logstep.sh "$WORK" AGENT STEP TOKENS TOOLS MS ATTEMPTS "NOTE"
   scripts/prompt.sh "$WORK" step LANG NEXT_STEP
   ```

   The tokens of a resumed agent's completion notice are cumulative, and its
   duration covers only the latest resumption. When an agent asks a question
   instead of finishing a step, the reply is the text of
   `prompts/question.txt` followed by the step message again. An agent gets
   no other help.

6. Grade the shootout, which writes `WORK/grades.tsv`:

   ```sh
   scripts/grade-all.sh "$WORK"
   ```

   `grade.sh` builds each program once, runs it, and compares its output,
   checksum line included, with `expected/TASK.txt` after removing trailing
   whitespace, blank lines, and the error reports that Ritchie services
   write to standard error. A program also fails when it contains an answer
   of `grade/checks.tsv` literally. The grade does not inspect how a program
   runs the lines of an order concurrently, and the time and load figures of
   step 7 measure the effect. For the orders task, `grade.sh` starts the
   program as a server, compares the output written up to its checksum line,
   sends the requests of `grade/probes.tsv`, and stops the server with
   SIGTERM. A probe with a total passes on status 200 and a JSON number equal
   to the total, and a probe marked `fail` passes on a status from 400 to
   599. A run that has not ended after 300 s fails. One program is graded
   with:

   ```sh
   CARGO_HOME="$WORK/cargo/home" scripts/grade.sh LANG TASK "$WORK/MODEL/shootout/LANG/rRUN/TASK"
   ```

7. Time every passing program and load-test every passing orders server,
   which writes `WORK/times.tsv` and `WORK/load.tsv`:

   ```sh
   scripts/perf-all.sh "$WORK"
   ```

   `time.sh LANG TASK DIR` builds the program once and runs it three times.
   It records the median wall time, which runs from the start of the
   process to its exit, or to the checksum line for the orders task.
   `load.sh LANG DIR` starts the orders server, waits for its checksum line
   and its port, and runs the load client. The client sends 50 warm-up
   requests and then 1000 measured requests in three runs: valid orders at
   concurrency 1, valid orders at concurrency 16, and at concurrency 16 a
   mix in which every fourth order fails on its first, middle, or last line,
   which `load.tsv` records as concurrency `16f`. A request counts as failed
   when a valid order is not answered with status 200 and its total, or
   when a failing order is not answered with a status from 400 to 599. For
   each run the client reports the failed requests, the p50 and p99
   latencies in ms, and the requests per second. The client runs on its own
   as `GOWORK=off go -C scripts/loadclient run . -n 1000 -c 1,16 -f 16`.

8. Run every final checkout demo with the 1400 ms budget, and measure lines
   changed and final lines. A Ritchie demo runs with `--debug` only when its
   build without the option is rejected with `error.catalog-construction`:

   ```sh
   scripts/verify.sh "$WORK"/*/multi/*/r*
   scripts/measure.sh "$WORK"/*/multi/*/r*
   ```

9. Judge every final checkout program on the same day with the demo output
   that `verify.sh` printed, and save each reply under `WORK/judgments/`:

   ```sh
   scripts/prompt.sh "$WORK" judge LANG MODEL RUN "DEMO ANSWER" "ELAPSED"
   ```

10. Print the tables:

    ```sh
    scripts/summary.sh "$WORK"
    ```

    The floor of a model and language is the mean of its two floor runs.
    The shootout table gives per model and language the mean tokens of a
    session and the mean tokens above the floor, the mean duration and
    attempts, the graded passes out of nine tasks per session, and the tasks
    that an agent claimed as passing but that failed grading. The tasks
    table gives the graded passes and the mean attempts of each task. The
    time and load tables give medians over the passing programs. The
    checkout table gives raw tokens, and a checkout agent pays the floor
    once, at step 1, so its tokens above the floor are its total minus the
    floor of its model and language.

## Checking the setup

`ref/` holds reference solutions in the layout of a session. Grading them
before any agent runs shows that the toolchains, the vendored crates, and
port 7824 work on the machine:

```sh
for t in calc graph islands ledger orders people scores stock wrap; do
  CARGO_HOME="$WORK/cargo/home" scripts/grade.sh ritchie $t "$PWD/ref/shootout/ritchie/$t"
done
```

`grade.sh` writes build products into the task directory, so a copy of
`ref/` in `WORK` keeps the repository clean.

## Reports

| Report | Run |
|---|---|
| [agent-coding-2026-11-15.md](reports/agent-coding-2026-11-15.md) | Ritchie on 2026-11-15, and Go, Rust, and TypeScript on 2026-11-12, with Haiku, Sonnet, and Opus agents |
| [agent-coding-2026-12-23.md](reports/agent-coding-2026-12-23.md) | Ritchie and the Rust and TypeScript orders programs on 2026-12-23, and the other Go, Rust, and TypeScript figures on 2026-11-12, with Haiku, Sonnet, and Opus agents |
