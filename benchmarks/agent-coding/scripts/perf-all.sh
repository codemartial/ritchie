#!/bin/bash
# perf-all.sh WORK [MODEL...]: time every program that WORK/grades.tsv records as PASS with time.sh, writing
# WORK/times.tsv (model lang run task median r1 r2 r3, in seconds), and load-test every passing orders
# program with load.sh, writing WORK/load.tsv (model lang run concurrency failed p50_ms p99_ms rps), where
# concurrency 16f is the mix with failing orders. A program that fails to build or run under time.sh or
# load.sh gets its reason in place of the figures.
H=$(cd "$(dirname "$0")" && pwd); W=$(cd "$1" && pwd); shift; models=${*:-haiku sonnet opus}
export CARGO_HOME=$W/cargo/home
: > "$W/times.tsv"; : > "$W/load.tsv"
for m in $models; do
  awk -F'\t' -v m="$m" '$1==m && $5=="PASS" {print $2, $3, $4}' "$W/grades.tsv" | while read -r l r t; do
    d=$W/$m/shootout/$l/$r/$t
    read -r _ _ med t1 t2 t3 < <("$H/time.sh" "$l" "$t" "$d" 2>/dev/null | tail -n 1)
    printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$m" "$l" "$r" "$t" "$med" "$t1" "$t2" "$t3" >> "$W/times.tsv"
    [ "$t" = orders ] || continue
    "$H/load.sh" "$l" "$d" 2>/dev/null | while read -r _ c n f p50 p99 rps; do
      case $c in
        c=*) printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$m" "$l" "$r" "${c#c=}" "${f#failed=}" "${p50#p50_ms=}" "${p99#p99_ms=}" "${rps#rps=}" ;;
        *) printf '%s\t%s\t%s\t%s\n' "$m" "$l" "$r" "$c $n $f $p50 $p99 $rps" ;;
      esac >> "$W/load.tsv"
    done
  done
done
cat "$W/times.tsv" "$W/load.tsv"
