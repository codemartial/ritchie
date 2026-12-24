#!/bin/bash
# logstep.sh WORK AGENT STEP TOKENS TOOLS MS ATTEMPTS [NOTE]: snapshot a checkout agent's program after STEP
# and append the cumulative figures of its latest completion notice to steps.tsv. The agent must have
# been recorded with record.sh as KIND multi. The duration of a resumed agent covers only its latest
# resumption, so MS is not cumulative.
set -eu
H=$(cd "$(dirname "$0")" && pwd); W=$1
read -r model lang run < <(awk -F'\t' -v a="$2" '$1==a && $4=="multi" {print $2, $3, $5}' "$W/agents.tsv")
[ -n "${model:-}" ] || { echo "logstep: unknown agent $2" >&2; exit 1; }
lines=$("$H/snap.sh" "$W/$model/multi/$lang/$run" "$(printf '%02d' "$3")")
printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$2" "$model" "$lang" "$run" "$3" "$4" "$5" "$6" "$7" "$lines" "${8:-}" >> "$W/steps.tsv"
echo "$model $lang $run step $3: $lines lines"
