# lib.sh: functions shared by grade.sh, time.sh, and load.sh, sourced by them. Each takes a language
# (ritchie, go, rust, or ts) and a task directory that holds one shootout program.
#
# A Rust program builds against the vendored crates of CARGO_HOME, which the caller sets to WORK/cargo/home.
# Ritchie programs run with RITCHIE_ENTRY_BUDGET_MS=$RITCHIE_BUDGET_MS, because 100,000 calls of solve in
# the orders task make more service calls than the default 2000 ms budget admits.
#
# ORDERS_PORT is unset, so that every orders program listens on port 7824. Grading, timing, and load testing
# run one program at a time.

PORT=7824
ORDERS_URL=http://127.0.0.1:$PORT/solution/Orders/total
RITCHIE_BUDGET_MS=${RITCHIE_BUDGET_MS:-120000}
RUN_LIMIT_S=${RUN_LIMIT_S:-300}
export RITCHIE_ENTRY_BUDGET_MS=$RITCHIE_BUDGET_MS GOWORK=off
unset ORDERS_PORT

# source_of LANG DIR: the program's source file.
source_of() {
  case $1 in
    ritchie) echo "$2/solution.ri" ;;
    go) echo "$2/solution.go" ;;
    rust) echo "$2/src/main.rs" ;;
    ts) echo "$2/solution.ts" ;;
  esac
}

# stream_of LANG: the file descriptor that carries program output, which is standard output in every
# language, because a Ritchie program writes its results with print.
stream_of() { echo 1; }

# build LANG DIR: build the program once with its toolchain, writing DIR/build.log, and set RUN to the
# command that runs the built program from DIR. A Ritchie program is built with --debug only when its build
# without the option is rejected with error.catalog-construction, as in verify.sh.
build() {
  _d=$2; RUN=
  case $1 in
    ritchie)
      rm -f "$_d/solution" "$_d/solution.run"
      (cd "$_d" && rcc --no-traceback --diagnostics=jsonl solution.ri) >"$_d/build.log" 2>&1
      if grep -q '"error.catalog-construction"' "$_d/build.log"; then
        (cd "$_d" && rcc --debug --no-traceback --diagnostics=jsonl solution.ri) >"$_d/build.log" 2>&1
      fi
      if [ -f "$_d/solution.run" ]; then RUN="rcrun solution.run"; elif [ -x "$_d/solution" ]; then RUN=./solution; fi ;;
    go) (cd "$_d" && go build -o solution.bin solution.go) >"$_d/build.log" 2>&1 && RUN=./solution.bin ;;
    rust) (cd "$_d" && cargo build --release --offline) >"$_d/build.log" 2>&1 && RUN=./target/release/solution ;;
    ts) : >"$_d/build.log"; RUN="bun run solution.ts" ;;
  esac
  [ -n "$RUN" ]
}

# serve_cmd LANG: the run command of a built orders program, which for Ritchie adds --serve.
serve_cmd() { if [ "$1" = ritchie ]; then echo "rcrun --serve solution.run"; else echo "$RUN"; fi; }

# now: the wall clock in seconds with microsecond resolution.
now() { perl -MTime::HiRes=time -e 'printf "%.6f\n", time'; }

# port_open: whether a server listens on the orders port.
port_open() { nc -z 127.0.0.1 "$PORT" >/dev/null 2>&1; }

# start LANG DIR CMD OUT ERR: start CMD in DIR in the background with the run limit, standard output to OUT
# and standard error to ERR, and set PID.
start() {
  (cd "$2" && exec perl -e 'alarm shift; exec @ARGV or die "cannot run: $!\n"' "$RUN_LIMIT_S" $3) >"$4" 2>"$5" </dev/null &
  PID=$!
}

# wait_checksum FILE: wait until FILE holds a checksum line while PID runs. It fails when PID exits first.
wait_checksum() {
  while :; do
    tail -n 3 "$1" 2>/dev/null | grep -q '^checksum [0-9][0-9]*$' && return 0
    kill -0 "$PID" 2>/dev/null || return 1
    sleep 0.02
  done
}

# wait_port: wait up to 10 s for the orders port to accept connections.
wait_port() {
  _i=0
  while [ $_i -lt 200 ]; do port_open && return 0; sleep 0.05; _i=$((_i + 1)); done
  return 1
}

# stop: send SIGTERM to PID, then SIGKILL after 2 s if it still runs, and reap it.
stop() {
  {
    kill -TERM "$PID"
    _i=0
    while kill -0 "$PID" && [ $_i -lt 40 ]; do sleep 0.05; _i=$((_i + 1)); done
    kill -KILL "$PID"
    wait "$PID"
  } 2>/dev/null
  return 0
}

# norm LANG FILE: the program output in FILE without trailing whitespace and blank lines.
norm() { sed 's/[[:space:]]*$//' "$2" | grep -v '^$'; }
