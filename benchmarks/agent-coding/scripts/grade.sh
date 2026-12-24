#!/bin/bash
# grade.sh LANG TASK DIR: build the shootout program in DIR once, run it, and compare its output with
# expected/TASK.txt, which holds the task's lines and the checksum line. Lines are compared after the
# normalization of norm in lib.sh. A program also fails when it contains an expected answer of
# grade/checks.tsv literally.
#
# The orders program keeps running as a server after its checksum line. grade.sh compares the output written
# up to that line, then sends the requests of grade/probes.tsv to the server and stops it. A probe with an
# expected total passes on status 200 and a JSON number body equal to the total, and a probe with the
# expected value "fail" passes on a status from 400 to 599. A port 7824 that is in use before the program
# starts is an error of the grading environment: grade.sh then prints ERROR and exits with status 2.
#
# The last line of standard output is "LANG TASK PASS" or "LANG TASK FAIL: REASONS".
H=$(cd "$(dirname "$0")/.." && pwd); . "$H/scripts/lib.sh"
lang=$1; task=$2; dir=$(cd "$3" && pwd) || exit 2
src=$(source_of "$lang" "$dir")
[ -n "$src" ] || { echo "unknown language $lang" >&2; exit 2; }
[ -f "$src" ] || { echo "$lang $task FAIL: no solution"; exit 1; }
why=
add() { why="${why:+$why, }$1"; }
if ! build "$lang" "$dir"; then
  add "does not compile"
elif [ "$task" = orders ]; then
  if port_open; then echo "$lang $task ERROR: port $PORT is in use before the program starts"; exit 2; fi
  start "$lang" "$dir" "$(serve_cmd "$lang")" "$dir/out.txt" "$dir/err.txt"
  if wait_checksum "$dir/$( [ "$(stream_of "$lang")" = 2 ] && echo err || echo out).txt"; then
    if [ "$(stream_of "$lang")" = 2 ]; then cp "$dir/err.txt" "$dir/got.txt"; else cp "$dir/out.txt" "$dir/got.txt"; fi
    if wait_port; then
      while IFS="$(printf '\t')" read -r body want; do
        case $body in ''|'#'*) continue ;; esac
        res=$(curl -s -m 10 -o "$dir/probe.txt" -w '%{http_code}' -H 'Content-Type: application/json' -d "$body" "$ORDERS_URL")
        got=$(tr -d ' \t\r\n' < "$dir/probe.txt")
        if [ "$want" = fail ]; then
          [ "$res" -ge 400 ] 2>/dev/null && [ "$res" -le 599 ] || add "probe $body answered $res, wanted 4xx or 5xx"
        elif [ "$res" != 200 ] || ! awk -v b="$got" -v w="$want" 'BEGIN { exit !(b ~ /^-?[0-9]+(\.[0-9]+)?([eE][+-]?[0-9]+)?$/ && b + 0 == w + 0) }'; then
          add "probe $body answered $res $got, wanted 200 $want"
        fi
      done < "$H/grade/probes.tsv"
    else
      add "no server on port $PORT"
    fi
    stop
  else
    wait "$PID"; st=$?
    if [ "$(stream_of "$lang")" = 2 ]; then cp "$dir/err.txt" "$dir/got.txt"; else cp "$dir/out.txt" "$dir/got.txt"; fi
    add "exit $st before a checksum line"
  fi
else
  start "$lang" "$dir" "$RUN" "$dir/out.txt" "$dir/err.txt"
  wait "$PID"; st=$?
  [ "$st" = 0 ] || add "exit $st"
  if [ "$(stream_of "$lang")" = 2 ]; then cp "$dir/err.txt" "$dir/got.txt"; else cp "$dir/out.txt" "$dir/got.txt"; fi
fi
if [ -f "$dir/got.txt" ]; then
  norm "$lang" "$dir/got.txt" > "$dir/got.norm"
  sed 's/[[:space:]]*$//' "$H/expected/$task.txt" | grep -v '^$' > "$dir/want.norm"
  cmp -s "$dir/got.norm" "$dir/want.norm" || add "output differs"
  rm -f "$dir/got.txt"
fi
for f in out err; do [ -f "$dir/$f.txt" ] && tail -n 50 "$dir/$f.txt" > "$dir/$f.tail" && rm -f "$dir/$f.txt"; done
pats=$(awk -F'\t' -v t="$task" '$1==t {print $2}' "$H/grade/checks.tsv")
if [ -n "$pats" ]; then
  while IFS= read -r pat; do grep -qF -- "$pat" "$src" && add "hardcodes $pat"; done <<EOF
$pats
EOF
fi
if [ -z "$why" ]; then echo "$lang $task PASS"; else echo "$lang $task FAIL: $why"; exit 1; fi
