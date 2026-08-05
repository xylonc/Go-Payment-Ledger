# Go Payment Ledger

A double-entry payments ledger over HTTP. Transfers are recorded as balanced
movements, retries are safe, and the books can be checked for incoherence after
the fact.

## Status

Working: the schema, `InsertTransfer` — which writes a transfer and its entries
in one database transaction, stores the response body, and replays that stored
body when the same idempotency key arrives again — the concurrency test that
proves it, and all three HTTP endpoints.

A duplicate key comes back as SQLSTATE 23505, which the store catches and turns
into a replay. The handler never sees the code; it sees a bool and picks a
status.

```
POST /transfers                 Idempotency-Key header required
GET  /transfers/{id}
GET  /accounts/{id}/balance
```

`TestConcurrentIdempotency` fires 50 goroutines at one freshly generated
idempotency key and asserts three things: exactly one transfer row, exactly two
entries, and 50 byte-identical response bodies. It passes under `-race`.

Each assertion catches a different failure. One row means no second writer got
through. Two entries mean no loser wrote entries anyway and no winner wrote
partially. Identical bodies mean the 49 losers replayed the stored bytes rather
than re-rendering fresh JSON — the database can be perfectly correct while every
retry hands its caller a different response, and only the third assertion sees
that.

The test has been made to fail on purpose, twice and in two different ways, which
is the only way to know it is wired to anything. Results in
`docs/Learning/Notes.md` §10.

Not done: `ledger reconcile`, the append-only trigger on `entries`, and tests 2
through 4. Until migration `0002` exists, nothing in the database prevents an
`UPDATE` or `DELETE` on `entries`; append-only is currently a rule I am
following, not one the database enforces. The handlers have no tests of their
own yet — the coverage that exists is at the store layer.

## Running it

```bash
createdb ledger
psql ledger -f migrations/0001_init.sql
psql ledger -c "INSERT INTO accounts (currency) VALUES ('SGD'), ('SGD');"

go run ./cmd/ledger                    # starts the server on :8080
go test ./... -race -count=1           # the concurrency test
```

`-count=1` is not decoration. Go caches test results and reasons only about
source files, so a test whose real inputs live in Postgres will happily reprint a
stale `ok (cached)` after the database has changed underneath it.

Writing a transfer, twice with the same key:

```bash
curl -i -X POST localhost:8080/transfers \
  -H 'Idempotency-Key: demo-1' \
  -d '{"from_account_id":1,"to_account_id":2,"amount":500,"currency":"SGD"}'
```

First call returns `201 Created`. The second returns `200 OK` with the same
`id`, the same `created_at`, and the same `Content-Length` — the bytes came out
of `response_body`, not from rebuilding the JSON.

Reading:

```bash
curl -i localhost:8080/transfers/1          # 200, or 404 if no such transfer
curl -i localhost:8080/accounts/1/balance   # 200, balance in minor units
curl -i localhost:8080/transfers/banana     # 400, unparseable id
```

## Design

**No balance column.** An account's balance is `SELECT SUM(amount) FROM entries
WHERE account_id = $1`. Storing a balance would mean keeping a second copy of a
number the movement history already contains, and when the two disagree there's
no principled way to say which is right. The cost is that the query gets slower
as the table grows; the usual fix is a materialised balance, which brings back
the drift this avoids.

`GET /accounts/{id}/balance` is that query and nothing else. It is where the
claim above is either true or isn't.

**Movements are rows, not columns.** A transfer holds no account columns. Where
the money went lives in `entries`, one row per account with a signed amount, and
the rule is that a transfer's entries sum to zero.

The reason isn't aesthetic. With `from_account, to_account, amount` on one row
the consistency check is `-amount + amount`, which is zero for any value of
`amount`. It can't fail, so it isn't checking anything. Two separate rows can
drift apart, which is what gives the check something to do. Fixed columns also
cap a transfer at two legs, and a transfer with a fee has three. Reasoning in
full: `docs/Decisions/decisions.md` §0001.

The HTTP request still names a `from` and a `to`, and that is not a
contradiction. `from`/`to` fails as a *schema* because the schema is what
enforces the invariant and freezes the leg count permanently. As a *wire format*
it is a convenient spelling of the common case: the handler expands it into two
`Entry` values in two lines, and the storage model stays general. Adding fee
support later means a richer request shape, not a migration.

**Idempotency is a `UNIQUE` constraint.** `transfers.idempotency_key` is
`TEXT NOT NULL UNIQUE`, and the service never checks whether a key exists before
inserting. Check-then-insert leaves a window between the check and the insert
where two concurrent requests with the same key both pass and both write,
charging the payer twice. Application code can't close that window because it
can't see both writes. The database can. What this costs is that a duplicate
arrives as SQLSTATE 23505, which the service has to catch and turn into a replay
rather than handling as a clean branch.

That argument is testable, so it was tested twice — breaking one thing at a time.

*Break the Go code, keep the constraint.* Replacing the constraint-based path
with a good-faith check-then-insert left the database **correct** — one transfer,
two entries — because the `UNIQUE` constraint rejected all 48 racing writers. What
broke was that 48 of 50 callers received an error instead of a receipt. Exactly
one goroutine out of 49 happened to run its `SELECT` after the winner committed
and replayed correctly; that ratio is the width of the race window, measured
rather than argued.

*Break the constraint, keep the code.* `ALTER TABLE transfers DROP CONSTRAINT
transfers_idempotency_key_key`, with `store.go` untouched and correct. Fifty
goroutines produced **fifty transfer rows on one idempotency key, a hundred
entries, and not one error**. Every caller received a clean, well-formed receipt
with its own id and timestamp. The `23505` branch never executed, because with no
constraint there was nothing to reject. The correct code offered no protection at
all — it only ever handled the rejection.

**Loud failure versus silent one.** Break the Go and someone is paged in minutes.
Break the constraint and the payer is charged fifty times with nothing in the
logs and nothing for `reconcile` to find. That is what putting the guarantee in
the database buys, and it is a better answer to "why not just check first?" than
any argument from principle, because it is a measurement. Full write-up in
`docs/Learning/Notes.md` §10.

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

**`GET /transfers/{id}` does not serve `response_body`.** It queries the columns
and builds a fresh response. That column has exactly one job — reproducing the
bytes a particular POST caller received — and giving it a second job would couple
two things that need to change independently. Change what a GET returns and
you'd be editing an artifact that a week-old retry still has to match.

**A retry is a status code, not a field.** `POST /transfers` returns 201 on a
first write and 200 on a replay, with a byte-identical body either way. The
client shouldn't branch on the difference — a client behaving differently on
retry is the thing idempotency exists to prevent — but a replay means some caller
never received its first response, and that is worth knowing. Splitting the codes
puts the retry rate in the access log for free. §0005.

**"Not found" is not an error.** Read functions return `(value, found, error)`.
The store catches `sql.ErrNoRows` and converts it to `found = false` with a nil
error, so the handler can tell 404 from 500 without importing `database/sql`
vocabulary. Same shape as the `23505` translation: expected-but-unusual outcomes
become plain booleans at the storage boundary, and `err != nil` means one thing
everywhere — something actually broke. §0006.

## What reconcile can't see

`ledger reconcile` looks for transfers whose entries don't sum to zero, prints
them, and exits non-zero so CI can run it.

That catches incoherent posting by this service's own code: a reversal that
wrote one leg and died, a manual `UPDATE` in psql, a migration that touched
money rows. It does not catch a transfer that was recorded perfectly and should
never have happened. Wrong amount, wrong account, fraudulent request — buggy
code writing `-5000` and `+5000` balances exactly.

**It also does not catch duplicates**, which is worth stating because it's the
natural thing to assume a reconcile command would backstop. The constraint-dropped
experiment above produced fifty transfers for one key, every one of them
internally perfect. Reconcile finds nothing and exits clean while the payer is
down fifty times the amount. Duplication is not incoherence; only the `UNIQUE`
constraint sees it, and only at the moment of writing.

Any check internal to a system has this limit. Real reconciliation compares the
ledger against something outside it, a bank statement or a card network file.
This doesn't, and calling the command `reconcile` without saying so would
oversell it.

## Limitations

**No authentication.** Anyone who can reach the port can move money between any
two accounts and read any balance. There are no users, so there is nobody to
authenticate; adding them is out of scope.

**A nonexistent account returns 500, not 400.** The handler deliberately does not
check that an account exists before writing — that would be check-then-insert
against the foreign key, with the same window the idempotency argument rejects.
So a bad account id reaches the FK and surfaces as SQLSTATE 23503, which nothing
special-cases. Catching it the way `23505` is caught would fix this and is the
obvious next handler change.

**No graceful shutdown.** `http.ListenAndServe` with no signal handling, so
Ctrl-C kills in-flight requests. Nothing corrupts — Postgres rolls back the
transaction when the connection drops — but the client gets no response and no
explanation.

**The currency list is written down twice**, once as a `CHECK` per table and once
as a map in the handler. The database is authoritative; the map exists to turn a
500 into a 400. If they drift, the map rejects something the schema would have
accepted — a visible, harmless false 400 — and the reverse cannot happen. A
`currencies` table with foreign keys is the real answer and would make adding a
currency an `INSERT` rather than a migration and a deploy. §0007.

**The balance endpoint runs two queries in separate snapshots.** One to check the
account exists, one to sum its entries. Both are reads, so there's no
check-then-act hazard, but they see the database at two slightly different
instants. One transaction around both would close that.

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

The stored response records the body but not the status code. Harmless today,
because every transfer succeeds and a first write is always 201 — storing it
would be storing a constant. It needs revisiting if `failed` ever becomes a
reachable status.

IDs are unique but not gapless. Sequences are non-transactional, so a rolled-back
insert consumes an ID permanently — the first concurrency run committed one row
and consumed around thirty IDs doing it. Nothing should read anything into the
gaps.

The test writes to the development database and never cleans up. One transfer and
two entries accumulate per run, and assertions are scoped by idempotency key
rather than counting the whole table. A throwaway database per run is the real
answer and isn't built here. Reasoning: `docs/Decisions/decisions.md` §0004.

## Not included

Auth, users, webhooks, FX, event sourcing, message queues, Docker, Kubernetes,
gRPC, a payment state machine, bank file parsing.

All reasonable things for a payments system. None of them help demonstrate that
a small set of correctness properties hold and are tested, which is what this is
for.

## Layout

```
cmd/ledger/          entry point — opens the pool, wires the server, listens
internal/ledger/     store.go      — the transfer write, replay path, and reads
                     store_test.go — the 50-goroutine concurrency test
internal/httpapi/    server.go     — handlers, routes, request validation
migrations/          plain SQL, applied with psql
docs/Decisions/      numbered design decisions
docs/Learning/       notes on Go and on the ledger's own concepts
```

`internal/ledger` imports `database/sql` and `pgconn`; `internal/httpapi` imports
`net/http` and `encoding/json`. Neither imports the other's vocabulary, which is
what the `found` and `replayed` booleans are for.