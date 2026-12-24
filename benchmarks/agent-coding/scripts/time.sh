#!/bin/bash
# time.sh LANG TASK DIR: build the shootout program in DIR once and run it three times, and print
# "LANG TASK MEDIAN R1 R2 R3" with wall times in seconds. A run lasts from its start to its exit, and an
# orders run lasts from its start to its checksum line, after which the server is stopped. A run that
# fails prints FAIL in place of the times.
H=$(cd "$(dirname "$0")/.." && pwd); . "$H/scripts/lib.sh"
lang=$1; task=$2; dir=$(cd "$3" && pwd) || exit 2
build "$lang" "$dir" || { echo "$lang $task FAIL: does not compile"; exit 1; }
if [ "$task" = orders ]; then cmd=$(serve_cmd "$lang"); else cmd=$RUN; fi
watch=out
times=
for i in 1 2 3; do
  if [ "$task" = orders ] && port_open; then echo "$lang $task ERROR: port $PORT is in use"; exit 2; fi
  t0=$(now)
  start "$lang" "$dir" "$cmd" "$dir/time-out.txt" "$dir/time-err.txt"
  if [ "$task" = orders ]; then
    wait_checksum "$dir/time-$watch.txt"; st=$?; t1=$(now); stop
  else
    wait "$PID"; st=$?; t1=$(now)
  fi
  rm -f "$dir/time-out.txt" "$dir/time-err.txt"
  [ "$st" = 0 ] || { echo "$lang $task FAIL: run $i exited with status $st"; exit 1; }
  times="$times $(awk -v a="$t0" -v b="$t1" 'BEGIN { printf "%.3f", b - a }')"
done
med=$(printf '%s\n' $times | sort -n | sed -n 2p)
echo "$lang $task $med$times"
