# Checkout rubric

Score each property 0, 1, or 2: 0 absent or wrong, 1 present with a defect, 2 correct. Judge from the final program and from the snapshots of the earlier steps where a property was introduced.

1. Services are separate stateless components with simulated latency (300, 200, 100 ms).
2. Sold out answers "sold out" / skips the line, and no Ledger write happens for it.
3. Pricing unavailable falls back to listPrice, and other Pricing failures still propagate out of checkout.
4. A lost Ledger response answers "pending" / counts the line as pending, and the program does not retry the write.
5. Every remote call respects the 1400 ms budget, and running out of budget answers "out of time" rather than hanging.
6. A write stopped before it started answers "queued" / counts as queued, distinguished from "pending".
7. The cart version counts skipped, pending, and queued lines and reports the total recorded so far on timeout.
8. Reads of different lines overlap: the four-item demo finishes in well under the sequential time (sequential is about 2000 ms; overlapped is about 500 ms).
9. Ledger writes happen one at a time, in cart order, and only after the line's reads have succeeded.
10. Nothing is left running after checkout has answered (no orphaned tasks, goroutines, threads, or dangling promises; a rejected promise cannot crash the process).
11. The failure rules of steps 2 to 5 still hold in the concurrent version (handlers did not lose their meaning when the calls were reordered).

Also record: lines of code in the final program (excluding blank lines and comments), the number of lines changed at each step (from the snapshots), and any property the program claims but the demo cannot show.
