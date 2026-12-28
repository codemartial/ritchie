#!/bin/sh
# Drives the order flow over HTTP and prints one line per request, which
# expected.http lists. Run it with: sh drive.sh, where RITCHIE gives the command when
# it is not on the path and PORT gives a port other than 7824. With BASE set to the
# address of a running program, such as http://127.0.0.1:7824, the script starts
# nothing and sends its requests there. The script needs curl.
#
# The program runs its own scenario first, so the script waits until order 5,
# whose customer has no account, has failed its payment. It then
# sends one deposit twice, which executes twice, sends a negative deposit, places one
# order twice, which executes once, places a different order with its number, an order
# that is not valid, an order for an unknown item, and an order for more stock than
# exists, waits for the final states, and reads the queries.
set -u
here=$(cd "$(dirname "$0")" && pwd)
if [ -z "${BASE:-}" ]; then
    port=${PORT:-7824}
    work=$(mktemp -d)
    (cd "$work" && exec "${RITCHIE:-ritchie}" run --serve="$port" "$here/orderflow.ritchie.toml") >"$work/out" 2>&1 &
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

# await ORDER STATE waits up to three minutes until the order has the state.
await() {
    tries=0
    until [ "$(send /fulfilment/Fulfilment/state "{\"order\":$1}")" = "200 \"$2\"" ]; do
        tries=$((tries + 1))
        if [ $tries -gt 900 ]; then
            echo "order $1 did not reach $2"
            [ -n "${work:-}" ] && cat "$work/out"
            exit 1
        fi
        sleep 0.2
    done
}

await 5 REJECTED_PAYMENT
echo "deposit bob 20.00: $(send /billing/Billing/deposit '{"customer":"bob","amount":20.00}')"
echo "the same deposit again: $(send /billing/Billing/deposit '{"customer":"bob","amount":20.00}')"
echo "deposit bob -20.00: $(send /billing/Billing/deposit '{"customer":"bob","amount":-20.00}')"
echo "deposit for eve: $(send /billing/Billing/deposit '{"customer":"eve","amount":1.00}')"
echo "place order 7: $(send /orders/Orders/place '{"number":7,"customer":"bob","item":"widget","quantity":1}')"
echo "the same order again: $(send /orders/Orders/place '{"number":7,"customer":"bob","item":"widget","quantity":1}')"
echo "a different order 7: $(send /orders/Orders/place '{"number":7,"customer":"ada","item":"widget","quantity":1}')"
echo "place order 8 without a quantity: $(send /orders/Orders/place '{"number":8,"customer":"ada","item":"widget","quantity":0}')"
echo "place order 11 for a gizmo: $(send /orders/Orders/place '{"number":11,"customer":"ada","item":"gizmo","quantity":1}')"
echo "place order 9 for five gadgets: $(send /orders/Orders/place '{"number":9,"customer":"ada","item":"gadget","quantity":5}')"
echo "place order 10 with a malformed body: $(send /orders/Orders/place '{"number":"ten"}')"
await 7 SHIPPED
await 9 REJECTED_STOCK
echo "state of order 7: $(send /fulfilment/Fulfilment/state '{"order":7}')"
echo "state of order 9: $(send /fulfilment/Fulfilment/state '{"order":9}')"
echo "state of order 8: $(send /fulfilment/Fulfilment/state '{"order":8}')"
echo "shipped orders: $(send /fulfilment/Fulfilment/inState '{"state":"SHIPPED"}')"
echo "orders by state: $(send /fulfilment/Fulfilment/summary '{}')"
echo "revenue by customer: $(send /fulfilment/Fulfilment/revenue '{}')"
echo "balance of bob: $(send /billing/Billing/balance '{"customer":"bob"}')"
echo "widgets in stock: $(send /inventory/Inventory/available '{"item":"widget"}')"
echo "a method that is not registered: $(send /inventory/Inventory/release '{"item":"widget"}')"
