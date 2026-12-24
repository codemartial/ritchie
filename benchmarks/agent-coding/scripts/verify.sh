#!/bin/bash
# verify.sh RUNDIR...: run the final checkout demo of each run with the 1400 ms budget and print its output
# on one line. A Ritchie demo runs with --debug only when its build without the option is rejected with
# error.catalog-construction, because its stubs construct catalog errors, and the Ritchie error reports on
# standard error are removed, as in grade.sh.
for d in "$@"; do
  if [ -f "$d/solution.ri" ]; then
    debug=; (cd "$d" && rcc --diagnostics=jsonl solution.ri 2>&1 | grep -q '"error.catalog-construction"') && debug=--debug
    out=$(cd "$d" && RITCHIE_ENTRY_BUDGET_MS=1400 rcrun $debug --no-traceback solution.ri 2>&1 </dev/null | awk '/^[A-Za-z]+! \{.*\}$|^[A-Za-z]+!$/ {skip=1; next} skip && /^  (at|raised by|via) / {next} {skip=0; print}')
  elif [ -f "$d/solution.go" ]; then out=$(cd "$d" && go run solution.go 2>&1 </dev/null)
  elif [ -f "$d/solution.rs" ]; then out=$(cd "$d" && rustc -O -o solution.bin solution.rs 2>/dev/null && ./solution.bin 2>&1 </dev/null)
  elif [ -f "$d/solution.ts" ]; then out=$(cd "$d" && bun run solution.ts 2>&1 </dev/null)
  fi
  printf '%s: %s\n' "$d" "$(echo "$out" | tr '\n' '|')"
done
