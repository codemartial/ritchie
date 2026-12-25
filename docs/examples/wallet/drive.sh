#!/bin/sh
# Drives the wallet program over HTTP and prints one line per request, which
# expected.http lists. Run it with: sh drive.sh, where RITCHIE gives the command when
# it is not on the path and PORT gives a port other than 7824. With BASE set to the
# address of a running program, such as http://127.0.0.1:7824, the script starts
# nothing and sends its requests there. The script needs curl.
#
# The program runs its own scenario first, so the script waits until the fees of cy
# have accrued three times. It then pays once, pays more
# than a balance holds, pays and deposits a negative amount, deposits for a member
# without a wallet, and reads the statement that a consumer wrote from the events of
# the payments.
set -u
here=$(cd "$(dirname "$0")" && pwd)
if [ -z "${BASE:-}" ]; then
    port=${PORT:-7824}
    work=$(mktemp -d)
    (cd "$work" && exec "${RITCHIE:-ritchie}" run --serve="$port" "$here/wallet.ritchie.toml") >"$work/out" 2>&1 &
    pid=$!
    trap 'kill $pid 2>/dev/null; rm -rf "$work"' EXIT
    BASE=http://127.0.0.1:$port
fi

# send PATH BODY prints the status and the body of the response.
send() {
    got=$(curl -s -w '\n%{http_code}' -X POST -H 'Content-Type: application/json' -d "$2" "$BASE$1")
    status=$(printf '%s' "$got" | tail -n 1)
    text=$(printf '%s' "$got" | sed '$d')
    printf '%s %s\n' "$status" "$text"
}

# await PATH BODY REPLY waits up to three minutes until the request receives the reply.
await() {
    tries=0
    until [ "$(send "$1" "$2")" = "$3" ]; do
        tries=$((tries + 1))
        if [ $tries -gt 900 ]; then
            echo "$1 $2 did not answer $3"
            [ -n "${work:-}" ] && cat "$work/out"
            exit 1
        fi
        sleep 0.2
    done
}

await /wallet/Bank/line '{"owner":"cy"}' '200 "cy: balance 5.00, fees owed 4.50 after 3 periods"'
echo "ada pays cy 20.00: $(send /wallet/Bank/pay '{"from":"ada","to":"cy","amount":20.00}')"
echo "cy pays bob 99.00: $(send /wallet/Bank/pay '{"from":"cy","to":"bob","amount":99.00}')"
echo "cy pays ada -20.00: $(send /wallet/Bank/pay '{"from":"cy","to":"ada","amount":-20.00}')"
echo "deposit of -5.00 for cy: $(send /wallet/Bank/deposit '{"owner":"cy","amount":-5.00}')"
echo "deposit for eve: $(send /wallet/Bank/deposit '{"owner":"eve","amount":1.00}')"
echo "deposit for cy: $(send /wallet/Bank/deposit '{"owner":"cy","amount":0.50}')"
await /wallet/Bank/statement '{"owner":"cy"}' '200 ["opened","+5.00 leaves 5.00","+20.00 leaves 25.00","+0.50 leaves 25.50"]'
echo "statement of cy: $(send /wallet/Bank/statement '{"owner":"cy"}')"
echo "wallet of ada: $(send /wallet/Bank/line '{"owner":"ada"}')"
echo "wallet of cy: $(send /wallet/Bank/line '{"owner":"cy"}')"
