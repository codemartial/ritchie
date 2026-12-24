#!/bin/bash
# load.sh LANG DIR: build the orders program in DIR, start it as a server, wait for its checksum line and its
# port, run the load client of scripts/loadclient with 1000 requests at each concurrency, and stop the server.
# The client sends valid orders at concurrency 1 and 16, and a mix in which every fourth order fails at
# concurrency 16, which it reports as 16f. Each output line is "LANG c=C n=N failed=F p50_ms=P p99_ms=Q rps=R".
H=$(cd "$(dirname "$0")/.." && pwd); . "$H/scripts/lib.sh"
lang=$1; dir=$(cd "$2" && pwd) || exit 2
build "$lang" "$dir" || { echo "$lang FAIL: does not compile"; exit 1; }
if port_open; then echo "$lang ERROR: port $PORT is in use"; exit 2; fi
watch=out
go -C "$H/scripts/loadclient" build -o "$dir/loadclient.bin" . || exit 2
start "$lang" "$dir" "$(serve_cmd "$lang")" "$dir/load-out.txt" "$dir/load-err.txt"
if wait_checksum "$dir/load-$watch.txt" && wait_port; then
  "$dir/loadclient.bin" -url "$ORDERS_URL" -n 1000 -c 1,16 -f 16 | sed "s/^/$lang /"; st=${PIPESTATUS[0]}
else
  echo "$lang FAIL: no server on port $PORT"; st=1
fi
stop
rm -f "$dir/load-out.txt" "$dir/load-err.txt" "$dir/loadclient.bin"
exit "$st"
