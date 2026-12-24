#!/bin/bash
# prompt.sh WORK KIND ARGS: print the prompt for one agent launch or message, with every path filled in.
#   floor    LANG MODEL RUN           the one-line task, workspace MODEL/floor/LANG/rRUN
#   shootout LANG MODEL RUN           all nine shootout tasks, workspace MODEL/shootout/LANG/rRUN
#                                     (with the session's orders port, see orders_port)
#   checkout LANG MODEL RUN           step 1 of the checkout, workspace MODEL/multi/LANG/rRUN
#   step     LANG N                   the message that sends checkout step N, for N from 2 to 7
#   judge    LANG MODEL RUN DEMO MS   the judge launch for a final checkout program and its demo output
# LANG is go, rust, ts, or ritchie.
set -eu
H=$(cd "$(dirname "$0")/.." && pwd); P=$H/prompts
W=$(cd "${1:?usage: prompt.sh WORK KIND ARGS}" && pwd); kind=${2:?}; lang=${3:?}; shift 3
budget=$(. "$H/scripts/lib.sh"; echo "$RITCHIE_BUDGET_MS")
fill() { sed -e "s|@SKILL@|$W/skill/ritchie|g" -e "s|@TASKS@|$W/tasks|g" -e "s|@CARGO@|$W/cargo/home|g" -e "s|@BUDGET@|$budget|g" -e "s|@TASK@|${task:-}|g" -e "s|@WORKSPACE@|${ws:-}|g" \
  -e "s|@STEP@|${step:-}|g" -e "s|@N@|${n:-}|g" -e "s|@RUN@|${run:-}|g" -e "s|@PORT@|${port:-}|g" "$1"; }
# orders_port LANG MODEL RUN: the orders port of a shootout session, 7900 + 30 L + 10 M + RUN - 1, where L is
# 0, 1, 2, 3 for go, rust, ts, ritchie and M is 0, 1, 2 for haiku, sonnet, opus, for RUN from 1 to 10. The
# ports lie from 7900 to 8019 and differ between any two sessions.
orders_port() {
  case $1 in go) l=0 ;; rust) l=1 ;; ts) l=2 ;; ritchie) l=3 ;; *) echo "prompt.sh: no orders port for language $1" >&2; exit 2 ;; esac
  case $2 in haiku) m=0 ;; sonnet) m=1 ;; opus) m=2 ;; *) echo "prompt.sh: no orders port for model $2" >&2; exit 2 ;; esac
  case $3 in [1-9]|10) ;; *) echo "prompt.sh: run $3 is not from 1 to 10" >&2; exit 2 ;; esac
  echo $((7900 + 30 * l + 10 * m + $3 - 1))
}
case $kind in
  floor) task=$W/tasks/hello.md; ws=$W/$1/floor/$lang/r$2; fill "$P/single-$lang.txt" ;;
  shootout) ws=$W/$1/shootout/$lang/r$2
    port=$(orders_port "$lang" "$1" "$2")
    fill "$P/shootout-$lang.txt" ;;
  checkout) step=$W/steps/01.md; ws=$W/$1/multi/$lang/r$2; fill "$P/checkout-$lang.txt" ;;
  step) n=$1; step=$W/steps/0$n.md
    if [ "$lang" = ts ]; then run="Run the demo"; else run="Compile, run the demo"; fi
    if [ "$n" = 7 ]; then fill "$P/step-last.txt"; else fill "$P/step.txt"; fi ;;
  judge) case $lang in go) name=Go ext=go ;; rust) name=Rust ext=rs ;; ts) name=TypeScript ext=ts ;; ritchie) name=Ritchie ext=ri ;; esac
    d=$W/$1/multi/$lang/r$2
    esc() { printf '%s' "$1" | sed -e 's/[\\&|]/\\&/g'; }
    demo=$(esc "$3"); ms=$(esc "$4")
    sed -e "s|@JUDGE@|$W/judge/judge-prompt.md|" -e "s|@LANG@|$name|" -e "s|@RUBRIC@|$W/judge/rubric.md|" \
      -e "s|@STEPS@|$W/steps|" -e "s|@FINAL@|$d/solution.$ext|" -e "s|@SNAPS@|$d/steps|" -e "s|@DEMO@|$demo|" -e "s|@MS@|$ms|" "$P/judge.txt" ;;
  *) echo "prompt.sh: unknown kind $kind" >&2; exit 2 ;;
esac
