#!/bin/sh
# Runs the laboratory on an empty store in memory and compares what it prints
# with expected.out. Run it with: sh test.sh, where RITCHIE gives the command
# when it is not on the path. The lines of the log go to standard error, which
# the comparison leaves out.
set -u
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
if ! "${RITCHIE:-ritchie}" run --data= "$here/src/lab.ritchie.toml" >"$work/out" 2>"$work/log"; then
    echo "the run failed"
    tail -n 20 "$work/log"
    exit 1
fi
diff "$here/expected.out" "$work/out" && echo "PASS"
