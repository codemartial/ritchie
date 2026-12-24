# System design benchmark

This benchmark measures how well coding agents design and evolve business
systems in Ritchie, Rust, and TypeScript. Each of five problems is a
business system that is built at a start stage and then changed five or six
times. Every stage is one fresh, headless Claude Code session (the coder)
that receives the stage's request and works in a git repository that holds
the result of the previous stage. A Claude Opus judge scores the last commit
of every stage against a fixed rubric, a checklist per stage, and
mechanical measurements that the harness takes from the code.

## Contents

| Path | Content |
|---|---|
| `problems.md` | the five problems, each with its start stage and its changes |
| `checklists/` | per problem, the requirements and edge cases of each stage that criterion D scores |
| `boundaries/` | per problem and stage, the parts that must be separate and those that should stay together, which criteria B and H use |
| `prompts/coder.md` | the coder prompt template, identical for all languages except the language note of `harness/config.json` |
| `../../skill/` | the Ritchie skill of the release: Ritchie coders receive `SKILL.md` in their system prompt and read its topic files under `skill/`, and the judge and the assessor receive all of them as material |
| `judge-rubric.md` | the rubric of criteria A to H, passed to the judge verbatim |
| `guarantees.md` | the 15 runtime guarantees of criterion I, passed to the assessor verbatim |
| `judge/rite-summary.md`, `judge/skills/` | further judge material: a summary of the Ritchie runtime model and the modularity review skills |
| `harness/` | the harness, a Go program that uses only the standard library, and its configuration |
| `plans/` | the plans of a full run, one per coder model |
| `reports/` | the published reports, one per run, named `system-design-YYYY-MM-DD.md` after the day of the run, with their charts |

## Requirements

- macOS. The harness confines the build of each stage with `sandbox-exec`,
  reads the Claude token from the login keychain with `security`, and reads
  memory and process figures with `memory_pressure`, `sysctl`, `ps`, and
  `lsof`.
- Go 1.27, git, and `cloc` on PATH.
- The `ritchie` command on PATH, installed from the repository root with
  `go -C src run ./cmd/ritchie-build --prefix PREFIX` and `PREFIX/bin` on
  PATH. The harness gives Ritchie coders `PREFIX/bin` and read access to
  `PREFIX`.
- Rust through rustup, Node.js 26, and the TypeScript compiler `tsc`. The
  `path` entries of the `rust` and `typescript` languages in
  `harness/config.json` name Homebrew locations and are edited for other
  installations.
- The Claude Code CLI at the path `claude` of `harness/config.json`, and a
  Claude subscription whose usage limits cover the run. The harness passes a
  long-lived token to every session and removes API keys from the
  environment. The token is created with `claude setup-token` and stored in
  the keychain under the service `tokenService` of `harness/config.json`:

  ```sh
  security add-generic-password -s claude-bench-token -a "$USER" -w "$TOKEN"
  ```

- Network access to crates.io and the npm registry for Rust and TypeScript
  coders. Ritchie coders have no network access.

## Running

All commands run in this directory. The harness keeps run records under
`runs/` and judge material under `cache/` of this directory, and coder
workspaces and caches under `work` of `harness/config.json`, which is
`~/system-design-work` and lies outside the repository, so that no coder
finds the benchmark material next to its workspace.

1. Build the harness and prepare the directories:

   ```sh
   GOWORK=off go -C harness build -o bench .
   harness/bench prepare
   ```

2. Check the sandbox, the network rules, the token, and message injection
   with one short Haiku session per language:

   ```sh
   harness/bench smoke -lang ritchie
   harness/bench smoke -lang rust
   harness/bench smoke -lang typescript
   ```

3. Run the coders and the judge for both models. A plan runs every stage of
   every track, which is one problem, language, and replica, and judges each
   stage once it is measured. A second judge run on a third of the stages,
   drawn by a hash of track and stage, measures agreement between judge
   runs. The harness pauses when the five-hour or seven-day usage of the
   subscription reaches the limits of `harness/config.json`, and a stopped
   run resumes where it stopped:

   ```sh
   harness/bench run -plan plans/sonnet.json
   harness/bench run -plan plans/opus.json
   ```

   `harness/bench status -plan P` shows the progress of a plan.

4. Assess the runtime guarantees of every stage and measure source and
   dependency sizes:

   ```sh
   harness/bench guarantees -plan plans/sonnet.json -every
   harness/bench sizes -plan plans/sonnet.json
   ```

   and the same for `plans/opus.json`.

5. Write the scores of each plan to `runs/PLAN-scores.csv`:

   ```sh
   harness/bench report -plan plans/sonnet.json
   harness/bench report -plan plans/opus.json
   ```

The CSV gives, per stage and judge run, criteria A to H, the judge's total
out of 100, and the coder's cost, steps, wall time, build and test results,
lines of code, and churn. `guarantees -every` writes criterion I of each
stage to `runs/PROBLEM/LANGUAGE/MODEL/rREPLICA/records/SSTAGE/guarantees.json`.
The reports compute the stage score with criterion I as

    I = 10 * (1 - deduction / number of applicable guarantees)
    score = (total * P / 100 + I) / (P + 10) * 100

where P is the sum of the maximum points of the judged criteria, 100 at
every stage but the start stage and 85 at the start stage, which has no
change to absorb.

## Plans

A plan specifies the problems, languages, replicas, and coder model, and sets
per stage a coder budget in USD, at most 80 turns, and at most 45 minutes.
Coders run at medium effort and the judge at high effort. The budget of a
Ritchie stage is 10 percent above that of the other languages. `coderSlots` and
`judgeSlots` set how many sessions run at once.

## Reports

[system-design-2026-12-10.md](reports/system-design-2026-12-10.md)
[system-design-2026-12-23.md](reports/system-design-2026-12-23.md)

The run of 2026-12-10 used a pre-release build of the Ritchie compiler that
accepts the programs of the Ritchie skill of that date.
