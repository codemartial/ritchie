#!/bin/bash
# measure.sh RUNDIR...: for each checkout run, the lines changed at each step (diff lines added plus
# removed against the previous snapshot) and the final non-blank, non-comment lines of code.
for d in "$@"; do
  prev=; printf '%s' "$d"
  for s in $(ls "$d/steps" 2>/dev/null | sort); do
    cur=$(ls "$d/steps/$s"/solution.* | head -1)
    if [ -n "$prev" ]; then changed=$(diff "$prev" "$cur" | grep -c '^[<>]'); else changed=$(grep -cv '^[[:space:]]*$' "$cur"); fi
    printf ' s%s:%s' "$s" "$changed"; prev=$cur
  done
  [ -n "$prev" ] && printf ' final_loc:%s' "$(grep -v '^[[:space:]]*$' "$prev" | grep -cv '^[[:space:]]*//')"
  printf '\n'
done
