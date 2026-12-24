#!/bin/bash
# grade-all.sh WORK [MODEL...]: grade every program of every shootout session under
# WORK/MODEL/shootout/LANG/rRUN and write WORK/grades.tsv (model lang run task result). A task directory
# that the session did not create grades FAIL: no solution.
H=$(cd "$(dirname "$0")" && pwd); W=$(cd "$1" && pwd); shift; models=${*:-haiku sonnet opus}
export CARGO_HOME=$W/cargo/home
tasks="calc graph islands ledger orders people scores stock wrap"
: > "$W/grades.tsv"
for m in $models; do for l in ritchie go rust ts; do for s in "$W"/$m/shootout/$l/r*; do
  [ -d "$s" ] || continue; r=$(basename "$s")
  for t in $tasks; do
    mkdir -p "$s/$t"
    res=$("$H/grade.sh" "$l" "$t" "$s/$t" 2>/dev/null | tail -n 1 | sed "s/^$l $t //")
    printf '%s\t%s\t%s\t%s\t%s\n' "$m" "$l" "$r" "$t" "$res" >> "$W/grades.tsv"
  done
done; done; done
cat "$W/grades.tsv"
