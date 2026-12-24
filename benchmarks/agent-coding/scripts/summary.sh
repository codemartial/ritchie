#!/bin/bash
# summary.sh WORK: the tables of the record files of WORK.
#   floor:     runs, mean tokens, and mean seconds per model and language
#   shootout:  per model and language, the sessions, the mean tokens of a session, the mean tokens above the
#              floor of the same model and language, the mean seconds, the mean attempts of a session, the
#              graded passes out of nine tasks per session, and the tasks that the agent claimed as passing
#              but that failed grading
#   tasks:     per model, language, and task, the graded passes out of the sessions and the mean attempts
#   time:      per model, language, and task, the median over passing programs of their median run times
#   load:      per model, language, and concurrency, the median p50 and p99 in ms and the median rps, where
#              concurrency 16f is the mix in which every fourth order fails
#   checkout:  per step, mean tokens added since the previous step, and the mean total per agent
W=$1; tab=$(printf '\t')
join -t "$tab" <(tail -n +2 "$W/agents.tsv" | sort) <(tail -n +2 "$W/tokens.tsv" | sort) > "$W/joined.tsv"
touch "$W/grades.tsv" "$W/claims.tsv"
echo "floor"
awk -F'\t' '$4=="floor" { k=$2 SUBSEP $3; n[k]++; t[k]+=$6; ms[k]+=$8 }
  END { for (k in n) { split(k, p, SUBSEP); printf "  %-7s %-8s %3d %8.0f %6.1f\n", p[1], p[2], n[k], t[k]/n[k], ms[k]/n[k]/1000 } }' "$W/joined.tsv" | sort
echo "shootout (model lang sessions tokens above-floor seconds attempts passes/tasks claimed-but-failed)"
awk -F'\t' -v grades="$W/grades.tsv" -v claims="$W/claims.tsv" '
BEGIN {
  while ((getline line < grades) > 0) { split(line, g, "\t"); pass[g[1] SUBSEP g[2] SUBSEP g[3] SUBSEP g[4]] = (g[5]=="PASS") }
  while ((getline line < claims) > 0) { split(line, c, "\t"); claim[c[1] SUBSEP c[2]] = c[3] }
}
$4=="floor" { k=$2 SUBSEP $3; fn[k]++; ft[k]+=$6 }
$4=="shootout" { k=$2 SUBSEP $3; n[k]++; t[k]+=$6; ms[k]+=$8; a[k]+=$9
  split("calc graph islands ledger orders people scores stock wrap", ts, " ")
  for (i in ts) { ok = pass[$2 SUBSEP $3 SUBSEP $5 SUBSEP ts[i]]; p[k] += ok; if (claim[$1 SUBSEP ts[i]]=="pass" && !ok) wrong[k]++ } }
END { for (k in n) { split(k, q, SUBSEP); fl = fn[k] ? ft[k]/fn[k] : 0
  printf "  %-7s %-8s %3d %8.0f %8.0f %6.1f %5.1f %3d/%-3d %3d\n", q[1], q[2], n[k], t[k]/n[k], t[k]/n[k]-fl, ms[k]/n[k]/1000, a[k]/n[k], p[k], 9*n[k], wrong[k] } }' "$W/joined.tsv" | sort
echo "tasks (model lang task passes/sessions mean-attempts)"
awk -F'\t' -v grades="$W/grades.tsv" -v claims="$W/claims.tsv" '
BEGIN {
  while ((getline line < grades) > 0) { split(line, g, "\t"); pass[g[1] SUBSEP g[2] SUBSEP g[3] SUBSEP g[4]] = (g[5]=="PASS") }
  while ((getline line < claims) > 0) { split(line, c, "\t"); att[c[1] SUBSEP c[2]] = c[4] }
}
$4=="shootout" { split("calc graph islands ledger orders people scores stock wrap", ts, " ")
  for (i in ts) { k = $2 SUBSEP $3 SUBSEP ts[i]; n[k]++; p[k] += pass[$2 SUBSEP $3 SUBSEP $5 SUBSEP ts[i]]; a[k] += att[$1 SUBSEP ts[i]] } }
END { for (k in n) { split(k, q, SUBSEP); printf "  %-7s %-8s %-8s %2d/%-2d %5.1f\n", q[1], q[2], q[3], p[k], n[k], a[k]/n[k] } }' "$W/joined.tsv" | sort
med() { sort -n | awk '{ v[NR]=$1 } END { if (NR) printf "%s", (NR % 2) ? v[(NR+1)/2] : (v[NR/2] + v[NR/2+1]) / 2 }'; }
if [ -s "$W/times.tsv" ]; then
  echo "time (model lang task programs median-seconds)"
  awk -F'\t' '$5 ~ /^[0-9.]+$/ { print $1, $2, $4 }' "$W/times.tsv" | sort -u | while read -r m l t; do
    v=$(awk -F'\t' -v m="$m" -v l="$l" -v t="$t" '$1==m && $2==l && $4==t && $5 ~ /^[0-9.]+$/ { print $5 }' "$W/times.tsv")
    printf '  %-7s %-8s %-8s %2d %8s\n' "$m" "$l" "$t" "$(printf '%s\n' "$v" | grep -c .)" "$(printf '%s\n' "$v" | med)"
  done
fi
if [ -s "$W/load.tsv" ]; then
  echo "load (model lang concurrency programs p50-ms p99-ms rps)"
  awk -F'\t' '$4 ~ /^[0-9]+f?$/ { print $1, $2, $4 }' "$W/load.tsv" | sort -u | while read -r m l c; do
    rows=$(awk -F'\t' -v m="$m" -v l="$l" -v c="$c" '$1==m && $2==l && $4==c' "$W/load.tsv")
    printf '  %-7s %-8s %3s %2d %8s %8s %8s\n' "$m" "$l" "$c" "$(printf '%s\n' "$rows" | grep -c .)" \
      "$(printf '%s\n' "$rows" | cut -f6 | med)" "$(printf '%s\n' "$rows" | cut -f7 | med)" "$(printf '%s\n' "$rows" | cut -f8 | med)"
  done
fi
echo "checkout"
tail -n +2 "$W/steps.tsv" | sort -t"$tab" -k1,1 -k5,5n | awk -F'\t' '
{ a=$1; k=$2 SUBSEP $3; s=$5; d = (a in prev) ? $6 - prev[a] : $6; prev[a]=$6
  T[k,s]+=d; N[k,s]++; A[k,s]+=$9; keys[k]=1; tot[k]+=d; runs[k SUBSEP a]=1 }
END { for (k in keys) { split(k, p, SUBSEP); nr=0; for (x in runs) { split(x, q, SUBSEP); if (q[1]==p[1] && q[2]==p[2]) nr++ }
  printf "  %-7s %-8s", p[1], p[2]; for (s=1; s<=7; s++) if (N[k,s]) printf " s%d:%6.0f/%d", s, T[k,s]/N[k,s], A[k,s]
  printf "  total:%7.0f (%d runs)\n", tot[k]/nr, nr } }' | sort
