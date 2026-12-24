# Benchmarks

Each directory holds one benchmark: its tasks, its harness, the
instructions to run it, and its published reports. The material is enough
to run a benchmark independently and collect new figures. A run on another
machine, with other model versions or another compiler commit, gives its
own results.

| Benchmark | Measures | Reports |
|---|---|---|
| [agent-coding](agent-coding/README.md) | the cost for coding agents of writing small programs and a seven-step service in Ritchie, Go, Rust, and TypeScript, and the speed of the programs they write | [`agent-coding/reports/`](agent-coding/reports/) |
| [system-design](system-design/README.md) | the design quality of business systems that coding agents build and change over six or seven stages in Ritchie, Rust, and TypeScript | [`system-design/reports/`](system-design/reports/) |

Every report is a Markdown file named `BENCHMARK-YYYY-MM-DD.md` after the
day of its run, in the `reports/` directory of its benchmark. A report
states its setup and its compiler build, and a report that compares runs
names the reports it compares.
