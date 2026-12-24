#!/bin/bash
# record.sh WORK AGENT MODEL LANG KIND NAME [TOKENS TOOLS MS [ATTEMPTS [NOTE]]]: record one finished agent.
# TOKENS, TOOLS, and MS are the total_tokens, tool_uses, and duration_ms of the agent's completion notice.
#   floor     NAME is rRUN, ATTEMPTS is the agent's own count, and NOTE its sentence.
#   shootout  NAME is rRUN, and the agent's reply is read from standard input. Each reply line of the form
#             "TASK pass N" or "TASK fail N" goes to claims.tsv (agent task claim attempts), the sum of the
#             attempts goes to tokens.tsv, and the last other nonblank line is the note.
#   multi     NAME is rRUN, with no figures; the steps of a checkout agent are logged with logstep.sh.
set -eu
W=$1; agent=$2; kind=$5
printf '%s\t%s\t%s\t%s\t%s\n' "$agent" "$3" "$4" "$kind" "$6" >> "$W/agents.tsv"
case $kind in
  floor) printf '%s\t%s\t%s\t%s\t%s\t%s\n' "$agent" "$7" "$8" "$9" "${10}" "${11:-}" >> "$W/tokens.tsv" ;;
  shootout)
    reply=$(cat)
    claims=$(printf '%s\n' "$reply" | tr -d '`*' | sed 's/^[[:space:]-]*//' | awk -v a="$agent" '
      tolower($0) ~ /^(calc|graph|islands|ledger|orders|people|scores|stock|wrap)[:]? +(pass|fail)[:,]? +[0-9]+/ {
        t = tolower($1); sub(/:$/, "", t); c = tolower($2); gsub(/[:,]/, "", c); printf "%s\t%s\t%s\t%s\n", a, t, c, $3 + 0 }')
    [ -n "$claims" ] && printf '%s\n' "$claims" >> "$W/claims.tsv"
    total=$(printf '%s\n' "$claims" | awk -F'\t' '{ s += $4 } END { print s + 0 }')
    note=$(printf '%s\n' "$reply" | tr -d '`*' | sed 's/^[[:space:]-]*//' | grep -Eiv '^(calc|graph|islands|ledger|orders|people|scores|stock|wrap)[:]? +(pass|fail)' | grep -v '^[[:space:]]*$' | tail -n 1 | tr '\t' ' ')
    printf '%s\t%s\t%s\t%s\t%s\t%s\n' "$agent" "$7" "$8" "$9" "$total" "$note" >> "$W/tokens.tsv"
    echo "$agent: $(printf '%s\n' "$claims" | grep -c .) task lines, $total attempts" ;;
  multi) ;;
  *) echo "record: unknown kind $kind" >&2; exit 2 ;;
esac
