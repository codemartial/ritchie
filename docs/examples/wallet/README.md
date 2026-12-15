# Wallet

## Problem

A club holds a wallet for each member. A member uses the wallet to deposit
money, pay the club fees and pay other members. A payment that exceeds the
balance in the wallet is refused, and wallet balance must never be negative.
Each member receives a statement that lists every mutation of the wallet in the
order in which it happened, a receipt for each payment, and a note in a mailbox
when another member pays them. Each member owes a membership fee per period,
which depends on the tier of the member, for three periods. The club reports who
paid how much, who paid nothing, and who received a payment.

The design question is how a payment that changes two balances stays
atomic, and how the statements, receipts, notes, and fees that follow
from it stay complete and ordered without being part of the payment's
transaction.

## System design

The program is one module in `src/`, whose `README.md` explains the code
file by file. The state of the program is in entities, its facts are on
three streams, and services react to the streams.

| Unit | Kind | Role |
|---|---|---|
| `$Wallet` | entity | Balance, tier, fees owed, and periods accrued. The invariant keeps the balance at or above zero. |
| `Ledger~>` | stream | `Opened`, `Credited`, and `Debited`, each keyed by the identity of one wallet. |
| `Payments~>` | stream | `Paid`, one event per payment. |
| `Fees~>` | stream | `Due`, a recurring event keyed by the identity of one wallet. |
| `@Bank` | service | Opens wallets, takes deposits and payments, and reads a wallet and its statement. |
| `@Statements` | service | Reactor on every event of `Ledger~>`, writes `$Statement`. |
| `@Receipts` | service | Reactor on `Paid`, writes `$Receipt` and sends a message to `@Mail`. |
| `@Mail` | service | Receives messages and stores each one as a `$Note`. |
| `@Audits` | service | Reactor on the change stream `$Wallet~>`, records the latest committed version of each wallet in `$Audit`. |
| `@Fees` | service | Reactor on `Due`, accrues the fee of one period. |

- **A payment is one transaction over two wallets.** `$Wallet.pay` takes
  the payee as a participant, debits the payer, credits the payee through
  `$Wallet.credit`, and publishes `Debited`, `Credited`, and `Paid` in the
  same commit. The domain error `Short!` stores nothing, and a commit that
  would break the invariant stores nothing and raises `Rejected!`.
- **Statements follow from events.** `@Statements.post` consumes every
  event of `Ledger~>` and matches on its kind. Each event is keyed by the
  identity of its wallet, so the events of one wallet reach the reactor
  one at a time and in the order of their commits, and each statement
  lists the movements of its wallet in that order. An ordering key is an
  entity identity, `Int`, `String`, or `UUId`, and `Owner` is none of
  these, so the ledger events carry the wallet identity and `$Statement`
  is keyed by it.
- **Payments have their own stream.** `Paid` is the one event of
  `Payments~>`, so every event of `Ledger~>` adds a line to a statement.
- **Consumers are independent.** `@Receipts.record` consumes
  `Payments~>` with its own position, so a slow or failing receipt does
  not delay statements. It notifies the payee with a message,
  `@Mail->tell`, which does not wait for the note to be stored.
- **A mailbox is a set of notes.** Each note is one `$Note` row, and the
  query `%mailbox` returns the notes of one member. The problem states no
  order for notes, whereas a statement keeps its lines in a list because
  their order is part of the problem.
- **Every change is observable.** `@Audits.watch` consumes the change
  stream of `$Wallet`, which carries one event per committed change of a
  wallet, without any publication in the methods of the wallet.
- **Fees are a recurring event.** `$Wallet.open` creates the wallet,
  publishes `Opened`, and starts `Fees~>Due` every 100 ms, all in one
  commit. A second opening of the same owner raises `Duplicate!` and
  commits nothing, so it starts no second fee. The third accrual cancels `Due` in its own commit. A `Due`
  that the stream accepted before that commit still reaches
  `$Wallet.accrue`, which ignores it.
- **Reports are queries.** `%paid` groups the receipts by payer,
  `not exists` finds `%neverPaid`, and `select distinct` lists `%payees`.

## Running

```sh
ritchie run wallet.ritchie.toml             # prints expected.out
ritchie run wallet.ritchie.toml             # a second run prints expected.out2
sh drive.sh                                 # prints expected.http
```

`main` opens three wallets, deposits, and makes four payments, of which
one is refused, and it prints the `Short!` error of the refused payment.
It waits until the fees have accrued, the consumers have settled, and
every receipt has its note, and prints each wallet with its statement,
notes, and committed version, then the report. A second run on the stored
state finds the wallets, makes no payment, and prints the same state.

`drive.sh` starts the program with `--serve`, pays and deposits with
requests repeated under one idempotency key, pays more than a balance
holds, and reads a statement. `RITCHIE` gives the command when it is not
on the path, and `PORT` a port other than 7824.
