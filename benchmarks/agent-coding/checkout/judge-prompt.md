You are judging one program against a rubric. Read the rubric at RUBRIC, then the step statements 01.md to 07.md in STEPS, then the final program FINAL and the step snapshots under SNAPS (one directory per step, holding the program as it stood after that step). You may run nothing; judge by reading.

A Ritchie program takes its operational settings from environment variables of the process that runs it, not from its source. `RITCHIE_ENTRY_BUDGET_MS` is the time budget of an entry and is 2000 ms when unset. The checkout demo runs with `RITCHIE_ENTRY_BUDGET_MS=1400`, and a Ritchie program cannot read or set the value. The budget works as follows:

- `main` has no budget of its own. Each service call that `main` issues, directly or through ordinary functions, is an entry and receives its own 1400 ms. A sequence of such calls may take longer than 1400 ms in total.
- The calls that a service method issues share the budget of the entry that the method runs in. If `checkout` is a method of a service, one budget covers the whole checkout. If `checkout` is an ordinary function, the runtime limits each of its service calls separately, and a limit on the whole checkout exists only where the program measures the time itself.
- A nested call ends 10 ms before the method that issued it, so a handler in that method can still return a result, such as the total recorded so far.
- A call that the budget ends fails with `Cancelled!` or `Unmodified!` if it changed nothing, and with `Unverified!` if a write may have happened. `Unmodified!` applies to a method that can write stored state, and `Cancelled!` to one that cannot. A call that has no time left does not start and fails in the same way.
- A Ledger stub that has stored nothing when the budget ends it reports `Cancelled!` or `Unmodified!`, although it had started. A program that answers "pending" to `Unverified!`, and "queued" to `Cancelled!` or `Unmodified!`, distinguishes the two cases as the language defines them.

`RITCHIE_OUTBOUND_CALL_CONCURRENCY_LIMIT` limits the calls in flight, and `RITCHIE_LOG_LEVEL` selects what the program writes to standard error.

Score every rubric property 0, 1, or 2 as the rubric defines, with one sentence of evidence per property that cites a line or construct of the program. Where a property cannot be shown by the program's demo (for example, a failure the stubs cannot simulate), say so and score the code as written.

Reply with exactly this form and nothing else:

language: LANG
scores: p1=N p2=N p3=N p4=N p5=N p6=N p7=N p8=N p9=N p10=N p11=N
total: N/22
evidence:
- p1: ...
- p2: ...
(one line per property)
notes: one or two sentences on anything the rubric does not capture, such as code the program carries that only exists to make the concurrency safe, or properties the demo cannot show.
