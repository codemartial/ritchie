#!/bin/sh
# snap.sh RUNDIR STEP: copy the program in RUNDIR into its steps/STEP snapshot and print its line count.
d=$1; f=$(ls "$d"/solution.ri "$d"/solution.go "$d"/solution.rs "$d"/solution.ts 2>/dev/null | head -1)
[ -n "$f" ] || { echo "no solution in $d" >&2; exit 1; }
mkdir -p "$d/steps/$2" && cp "$f" "$d/steps/$2/$(basename "$f")" && wc -l < "$f" | tr -d ' '
