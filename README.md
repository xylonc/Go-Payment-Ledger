# Go Payment Ledger

![CI](https://github.com/xylonc/Go-Payment-Ledger/actions/workflows/ci.yml/badge.svg)

A double-entry payments ledger over HTTP. Transfers are recorded as balanced
movements, retries are safe, and the books can be checked for incoherence after
the fact.

## Status

Working: the schema, `InsertTransfer` — which writes a transfer and its entries
in one database transaction, stores the response body, and replays that stored
body when the same idempotency key arrives again — the concurrency test that
proves it, all three HTTP endpoints, and the `reconcile` command.

A duplicate key comes back as SQLSTATE 23505, which the store catches and turns
into a replay. The handler never sees the code; it sees a bool and picks a
status.

```
POST /transfers                 Idempotency-Key header required
GET  /transfers/{id}
GET  /accounts/{id}/balance

reconcile                       separate binary; exits non-zero on discrepancies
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
`docs/Learning/Notes.md` section 10.

`reconcile` was verified the same way before anything was claimed about it: both
checks observed firing against deliberately corrupted data and staying silent
against clean data, with the exit code checked at both values. One of those runs
was a false pass — the corrupting `UPDATE` matched no rows, and the output was
indistinguishable from a working check. section 11.

Not done: the append-only trigger on `entries`, any insufficient-funds check, and
tests 2 through 4. Until migration `0002` exists, nothing in the database prevents
an `UPDATE` or `DELETE` on `entries`; append-only is currently a rule I am
following, not one the database enforces. The handlers have no tests of their own
yet, and neither does `reconcile` — the automated coverage that exists is at the
store layer.

Every push and pull request runs in GitHub Actions against a fresh PostgreSQL:
apply `0001_init.sql`, seed two accounts, run `TestConcurrentIdempotency` under
`-race`, then run `reconcile` over the books the test just wrote. The run fails
if any step does. The workflow is `.github/workflows/ci.yml`.

## Running it

```bash
createdb ledger
psql ledger -f migrations/0001_init.sql
psql ledger -c "INSERT INTO accounts (currency) VALUES ('SGD'), ('SGD');"

go run ./cmd/ledger                    # starts the server on :8080
go run ./cmd/reconcile                 # checks the books, exits 0 or 1
go test ./... -race -count=1           # the concurrency test
```

All three connect to `postgres:///ledger?host=/var/run/postgresql`, the local
Unix socket, unless `DATABASE_URL` is set, in which case they use that instead.
CI sets it to the throwaway database it starts for each run. The choice is made
once, up front, with no fallback: a wrong `DATABASE_URL` fails to connect rather
than quietly using the local database.

`-count=1` is not decoration. Go caches test results and reasons only about
source files, so a test whose real inputs live in Postgres will happily reprint a
stale `ok (cached)` after the database has changed underneath it.

Writing a transfer, twice with the same key:

```bash
curl -i -X POST localhost:8080/transfers \
  -H 'Idempotency-Key: demo-1' \
  -d '{"from_account_id":1,"to_account_id":2,"amount":500,"currency":"SGD"}'
```

First call returns `201 Created`. The second returns `200 OK` with the same `id`,
the same `created_at`, and the same `Content-Length` — the bytes came out of
`response_body`, not from rebuilding the JSON.

Reading:

```bash
curl -i localhost:8080/transfers/1          # 200, or 404 if no such transfer
curl -i localhost:8080/accounts/1/balance   # 200, balance in minor units
curl -i localhost:8080/transfers/banana     # 400, unparseable id
```

Checking the books, including on purpose:

```bash
go run ./cmd/reconcile ; echo $?            # 0, and a success line

psql ledger -c "UPDATE entries SET amount = -400 WHERE transfer_id = 1 AND amount < 0;"
go run ./cmd/reconcile ; echo $?            # names transfer 1 and its sum, exits 1
```

`echo $?` is the point of that exercise. The log lines can be right while the
exit code is wrong, and CI reads only the code. Check the `UPDATE 1` in psql's
output too — an `UPDATE 0` means the corruption never landed and the clean result
means nothing.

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
full: `docs/Decisions/decisions.md` section 0001.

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
`docs/Learning/Notes.md` section 10.

`ON CONFLICT DO NOTHING` would remove the error and with it the protection: no
error, no row, no id, and no way for the code to tell "I just wrote this" from
"this already existed". The entry-writing loop would run regardless, and the
transfer would end up with four entries that sum to zero. Reconcile would pass.
The failure is the mechanism.

**The response body is stored, not rebuilt.** `transfers.response_body` holds the
exact JSON the first caller received. Rebuilding it from the row on each retry
would work until a deploy changed the response shape, at which point a retry of an
older transfer returns different bytes than the original call did. That's
re-rendering, not replaying. It's `TEXT` rather than `jsonb` because `jsonb`
normalises whitespace and key order, and the promise here is about bytes.

`created_at` comes from Postgres, so the body can't be built until the row
exists. The insert writes an empty placeholder and updates it inside the same
transaction. Reasoning in full: `docs/Decisions/decisions.md` section 0002.

`InsertTransfer` returns that body rather than the transfer id, so the JSON is
constructed in exactly one place and the first-write and replay paths cannot
drift apart. section 0003.

**`GET /transfers/{id}` does not serve `response_body`.** It queries the columns
and builds a fresh response. That column has exactly one job — reproducing the
bytes a particular POST caller received — and giving it a second job would couple
two things that need to change independently. Change what a GET returns and you'd
be editing an artifact that a week-old retry still has to match.

**A retry is a status code, not a field.** `POST /transfers` returns 201 on a
first write and 200 on a replay, with a byte-identical body either way. The
client shouldn't branch on the difference — a client behaving differently on
retry is the thing idempotency exists to prevent — but a replay means some caller
never received its first response, and that is worth knowing. Splitting the codes
puts the retry rate in the access log for free. section 0005.

**"Not found" is not an error.** Read functions return `(value, found, error)`.
The store catches `sql.ErrNoRows` and converts it to `found = false` with a nil
error, so the handler can tell 404 from 500 without importing `database/sql`
vocabulary. Same shape as the `23505` translation: expected-but-unusual outcomes
become plain booleans at the storage boundary, and `err != nil` means one thing
everywhere — something actually broke. section 0006.

## What reconcile can and can't see

`reconcile` runs two checks, prints what they find, and exits non-zero so CI can
act on it; CI runs it after the tests on every push. It repairs nothing.

The first looks for transfers whose entries don't sum to zero. The second looks
for transfers with no entries at all — which the first structurally cannot see,
because `GROUP BY transfer_id` emits no group for a transfer that has no rows to
group. Delete both entries of a transfer and the sum check reports nothing while a
row still asserts that money moved. Verified: that run produced one line of
output, from the second check only. section 11.

Together they catch incoherent posting by this service's own code: a reversal that
wrote one leg and died, a manual `UPDATE` in psql, a migration that touched money
rows. They do not catch a transfer that was recorded perfectly and should never
have happened. Wrong amount, wrong account, fraudulent request — buggy code
writing `-5000` and `+5000` balances exactly.

**They also do not catch duplicates**, which is worth stating because it's the
natural thing to assume a reconcile command would backstop. The constraint-dropped
experiment above produced fifty transfers for one key, every one of them
internally perfect. Reconcile finds nothing and exits clean while the payer is
down fifty times the amount. Duplication is not incoherence; only the `UNIQUE`
constraint sees it, and only at the moment of writing.

**Nor do they catch a currency mismatch between a transfer and its entries**, and
that omission is deliberate rather than an oversight. Unlike the two checks above,
that one *can* be expressed declaratively — a composite foreign key from
`entries (transfer_id, currency)` to a `UNIQUE (id, currency)` on `transfers`
refuses the bad write outright. Detecting afterwards what the schema could refuse
outright is the weaker answer, and it's the trade this whole project argues
against. Not built yet. section 0008.

Any check internal to a system has this limit. Real reconciliation compares the
ledger against something outside it, a bank statement or a card network file. This
doesn't, and calling the command `reconcile` without saying so would oversell it.

## Limitations

**No authentication.** Anyone who can reach the port can move money between any
two accounts and read any balance. There are no users, so there is nobody to
authenticate; adding them is out of scope.

**No insufficient-funds check.** Nothing anywhere prevents an account going
negative. This is not an oversight of validation — it's an unsolved concurrency
problem. The obvious implementation reads the balance and then decides, which is
check-then-act with exactly the window the idempotency argument above rejects:
two concurrent transfers can both read a sufficient balance and both commit. The
honest fixes are a row lock on the account or serialisable isolation with retry,
and neither is built.

**A nonexistent account returns 500, not 400.** The handler deliberately does not
check that an account exists before writing — that would be check-then-insert
against the foreign key, with the same window. So a bad account id reaches the FK
and surfaces as SQLSTATE 23503, which nothing special-cases. Catching it the way
`23505` is caught would fix this and is the obvious next handler change.

**No graceful shutdown.** `http.ListenAndServe` with no signal handling, so Ctrl-C
kills in-flight requests. Nothing corrupts — Postgres rolls back the transaction
when the connection drops — but the client gets no response and no explanation.

**The currency list is written down twice**, once as a `CHECK` per table and once
as a map in the handler. The database is authoritative; the map exists to turn a
500 into a 400. The argument for why that's safe was that drift can only go one
direction — and it went both directions in practice: the migration said `MYR`
while the map said `EUR` for several days, so `EUR` passed the map and was
rejected by the `CHECK`, producing exactly the 500 the map exists to prevent.
Fixed by changing the map. The lesson is that "drift can only go one way" was a
claim about two specific lists, not a property of the design. A `currencies` table
with foreign keys is the real answer. section 0007.

**The balance endpoint runs two queries in separate snapshots.** One to check the
account exists, one to sum its entries. Both are reads, so there's no
check-then-act hazard, but they see the database at two slightly different
instants. One transaction around both would close that.

**`reconcile` has no automated test.** Both checks have been verified by hand
(section 11) and neither is guarded against regression. That is test 4, and it matters
more than the other two outstanding tests because one of those manual runs was
already a false pass.

CI running `reconcile` does not change this. CI only ever runs it against clean
books, so it proves the command exits 0 on good data and says nothing about bad
data: a `reconcile` broken to always exit 0 would pass CI just the same. Test 4
needs to corrupt the books on purpose and assert a non-zero exit.

**`reconcile` scans both tables in full** with no index support and no time
window. Fine at this size, and it's deliberately not in the request path. At
volume it would need scoping, which raises the unanswered question of whether
anything older than the window is ever re-checked.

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
rather than counting the whole table. CI already gets a throwaway database per
run; locally the test still writes into the development database, and doing the
same there isn't built. Reasoning: `docs/Decisions/decisions.md` section 0004.

## Not included

Auth, users, webhooks, FX, event sourcing, message queues, Docker, Kubernetes,
gRPC, a payment state machine, bank file parsing.

All reasonable things for a payments system. None of them help demonstrate that a
small set of correctness properties hold and are tested, which is what this is
for.

## Layout

```
cmd/ledger/          entry point — opens the pool, wires the server, listens
cmd/reconcile/       entry point — runs the checks, prints, picks an exit code
internal/ledger/     store.go      — the transfer write, replay path, and reads
                     reconcile.go  — the two invariant checks
                     store_test.go — the 50-goroutine concurrency test
internal/httpapi/    server.go     — handlers, routes, request validation
internal/config/     config.go     — picks the database address: DATABASE_URL or the local socket
migrations/          plain SQL, applied with psql
.github/workflows/   ci.yml        — the CI run: fresh Postgres, migrate, seed, test, reconcile
docs/Decisions/      numbered design decisions
docs/Learning/       notes on Go and on the ledger's own concepts
docs/Architecture/   the shape of the whole thing
```

`internal/ledger` imports `database/sql` and `pgconn`; `internal/httpapi` imports
`net/http` and `encoding/json`; `cmd/` imports neither's vocabulary and speaks
only HTTP wiring or CLI. That is what the `found` and `replayed` booleans are for.