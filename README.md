# Go Payment Ledger

A double-entry payments ledger over HTTP. Transfers are recorded as balanced
movements, retries are safe, and the books can be checked for incoherence after
the fact.

## Status

Working: the schema, and `InsertTransfer`, which writes a transfer and its
entries in one database transaction, stores the response body, and replays that
stored body when the same idempotency key arrives again. A duplicate key comes
back as SQLSTATE 23505, which the function catches and turns into a replay — the
caller cannot tell a first write from a retry, and does not need to.

Verified by hand: two sequential calls with the same key return byte-identical
JSON, the second carrying the timestamp of the first. That proves the logic. It
does not prove the constraint is what holds the line rather than timing — two
requests thirty seconds apart would behave the same way under a check-then-insert
that has a race in it. Only concurrent requests distinguish the two, and that
test is not written yet.

Not done: the 50-goroutine concurrency test, the HTTP handlers, the balance
query, `ledger reconcile`, the append-only trigger on `entries`, and the
remaining tests. Until migration `0002` exists, nothing in the database prevents
an `UPDATE` or `DELETE` on `entries`; append-only is currently a rule I am
following, not one the database enforces.

## Running it

```bash
createdb ledger
psql ledger -f migrations/0001_init.sql
psql ledger -c "INSERT INTO accounts (currency) VALUES ('SGD'), ('SGD');"
go run ./cmd/ledger
```

There is no server yet. `cmd/ledger` currently writes one hardcoded transfer and
prints the response body. Run it twice without changing the key and it prints
the same bytes the second time.

## Design

**No balance column.** An account's balance is `SELECT SUM(amount) FROM entries
WHERE account_id = $1`. Storing a balance would mean keeping a second copy of a
number the movement history already contains, and when the two disagree there's
no principled way to say which is right. The cost is that the query gets slower
as the table grows; the usual fix is a materialised balance, which brings back
the drift this avoids.

**Movements are rows, not columns.** A transfer holds no account columns. Where
the money went lives in `entries`, one row per account with a signed amount, and
the rule is that a transfer's entries sum to zero.

The reason isn't aesthetic. With `from_account, to_account, amount` on one row
the consistency check is `-amount + amount`, which is zero for any value of
`amount`. It can't fail, so it isn't checking anything. Two separate rows can
drift apart, which is what gives the check something to do. Fixed columns also
cap a transfer at two legs, and a transfer with a fee has three. Reasoning in
full: `docs/Decisions/decisions.md` §0001.

**Idempotency is a `UNIQUE` constraint.** `transfers.idempotency_key` is
`TEXT NOT NULL UNIQUE`, and the service never checks whether a key exists before
inserting. Check-then-insert leaves a window between the check and the insert
where two concurrent requests with the same key both pass and both write,
charging the payer twice. Application code can't close that window because it
can't see both writes. The database can. What this costs is that a duplicate
arrives as SQLSTATE 23505, which the service has to catch and turn into a replay
rather than handling as a clean branch.

`ON CONFLICT DO NOTHING` would remove the error and with it the protection: no
error, no row, no id, and no way for the code to tell "I just wrote this" from
"this already existed". The entry-writing loop would run regardless, and the
transfer would end up with four entries that sum to zero. Reconcile would pass.
The failure is the mechanism.

**The response body is stored, not rebuilt.** `transfers.response_body` holds
the exact JSON the first caller received. Rebuilding it from the row on each
retry would work until a deploy changed the response shape, at which point a
retry of an older transfer returns different bytes than the original call did.
That's re-rendering, not replaying. It's `TEXT` rather than `jsonb` because
`jsonb` normalises whitespace and key order, and the promise here is about
bytes.

`created_at` comes from Postgres, so the body can't be built until the row
exists. The insert writes an empty placeholder and updates it inside the same
transaction. Reasoning in full: `docs/Decisions/decisions.md` §0002.

`InsertTransfer` returns that body rather than the transfer id, so the JSON is
constructed in exactly one place and the first-write and replay paths cannot
drift apart. §0003.

## What reconcile can't see

`ledger reconcile` looks for transfers whose entries don't sum to zero, prints
them, and exits non-zero so CI can run it.

That catches incoherent posting by this service's own code: a reversal that
wrote one leg and died, a manual `UPDATE` in psql, a migration that touched
money rows. It does not catch a transfer that was recorded perfectly and should
never have happened. Wrong amount, wrong account, fraudulent request — buggy
code writing `-5000` and `+5000` balances exactly.

Any check internal to a system has this limit. Real reconciliation compares the
ledger against something outside it, a bank statement or a card network file.
This doesn't, and calling the command `reconcile` without saying so would
oversell it.

## Limitations

Idempotency keys accumulate forever. There's no retention policy, and adding one
raises a question this project doesn't answer about what a retry after expiry
should mean.

`SUM` over entries gets slower with volume. Materialised balances are the answer
and they reintroduce the drift described above. That trade isn't made here.

Isolation levels are untouched. `SERIALIZABLE` is the safest and the slowest;
this runs at the Postgres default and doesn't measure the difference.

One Postgres node. No replication, no sharding.

`response_body` can be empty in principle. The column is `NOT NULL`, but `''`
satisfies that, and the stronger `CHECK (response_body <> '')` isn't available:
the insert writes a placeholder and updates it in the same transaction, and
Postgres evaluates `CHECK` per statement. Deferring it would work, except
Postgres only defers `UNIQUE`, `PRIMARY KEY`, `FOREIGN KEY` and `EXCLUDE`.

IDs are unique but not gapless. Sequences are non-transactional, so a rolled-back
insert consumes an ID permanently. Nothing should read anything into the gaps.

## Not included

Auth, users, webhooks, FX, event sourcing, message queues, Docker, Kubernetes,
gRPC, a payment state machine, bank file parsing.

All reasonable things for a payments system. None of them help demonstrate that
a small set of correctness properties hold and are tested, which is what this is
for.

## Layout

```
cmd/ledger/          entry point
internal/ledger/     store.go — the transfer write and replay path
migrations/          plain SQL, applied with psql
docs/Decisions/      numbered design decisions
docs/Learning/       notes on Go and on the ledger's own concepts
```