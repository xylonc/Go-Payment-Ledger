# Ledger Concepts

System-level notes: vocabulary, invariants, and the safety mechanisms.
Language-specific notes live in `Go.md`.

---

## 1. Vocabulary

| Term | Meaning here |
|---|---|
| **transfer** | The business event. "$5 moved from account 1 to account 2." One row in `transfers`. |
| **DB transaction** | Postgres's atomicity mechanism. `BEGIN … COMMIT`. |
| **entry** (a.k.a. *leg*) | One side of a transfer — one account, one signed amount. One row in `entries`. |

"Transaction" is ambiguous and worth avoiding unqualified — say *transfer* for
the business event, *DB transaction* for the Postgres construct.

"Leg" is finance jargon for one side of a transaction. Nothing technical rides
on the name; this project uses `Entry` to match the table.

**Double-entry** = the bookkeeping rule that a transfer's entries sum to zero.
**Duplicate** = the same request written twice.

Different problems, different mechanisms. Don't conflate them.

**One transfer produces three rows:** one in `transfers`, two in `entries`.

---

## 2. The core invariant

```sql
SELECT transfer_id
FROM entries
GROUP BY transfer_id
HAVING SUM(amount) <> 0;
```

Any transfer returned by that query is broken. That query is essentially the
whole `ledger reconcile` command.

Direction is carried by the **sign** of the amount — negative leaves, positive
arrives. There is no separate in/out column, and no `from`/`to` columns.

Two is the minimum, not a magic number. Money doesn't appear or vanish; it
leaves one place and arrives at another, so the smallest honest record of a
movement is two rows. Three legs (payer −500, payee +470, fee +30) is equally
valid and still sums to zero. Double-entry is just the two-leg case.

---

## 3. Money representation

- **Integer, minor units.** `500` = five dollars, in cents. Never a float.
- **Currency in its own `CHAR(3)` column**, alongside the amount. `'SGD'`.
- Entry rows take their currency **from the transfer**, not from per-entry
  input. There is no code path that could produce a mixed-currency transfer,
  because there is no variable that could differ. Hard rule 7 enforced by
  construction rather than by a check.

---

## 4. The two mechanisms, and why both

Different axes. Neither substitutes for the other.

| | Scope | Protects against |
|---|---|---|
| **Atomicity** (DB transaction) | *within* one request | partial writes — a transfer row with one entry, or none |
| **Uniqueness** (`UNIQUE` constraint) | *across* requests | the same request written twice |

Atomicity reasons about **one** transaction: all of it lands or none does. Two
retries are **two separate transactions**. Each is internally consistent, each
commits cleanly, and atomicity never sees them together — you get two flawlessly
atomic duplicate transfers.

Only the unique constraint reasons across time. It is a permanent fact about the
table that outlives the transaction that wrote it.

Two collision cases, both handled by the constraint:

- **Retry after failure** — the first transfer already committed, so the second
  insert collides with committed data.
- **Two arriving simultaneously** — nothing committed yet. Postgres makes the
  second *block* on the index entry until the first commits or rolls back, then
  rejects or admits it accordingly. This is the window a `SELECT`-then-`INSERT`
  leaves open, and it is what the 50-goroutine test exercises.

### Why the second case works at all

A DB transaction is **not** a staging area. Every statement executes immediately
and writes real rows. What `COMMIT` changes is **visibility** — rows are marked
with the transaction id and other connections treat them as not-yet-there.
`ROLLBACK` marks the transaction dead and those rows become permanently
invisible.

*Written immediately, revealed at commit. Not accumulated then sent.*

If a transaction were a local buffer, two duplicates could each build their own
batch and both flush successfully. Because the write is real and immediate, the
unique index is consulted at that moment, and the second request blocks.

### What blocking actually buys, beyond correctness

Worth being precise, because it is not what you'd guess: the second request does
**not** receive an error straight away. It waits.

Postgres cannot decide yet. If the first transaction commits, the second is a
duplicate. If it rolls back, the second is legitimate. So the second request
sits on that one index entry until the question is answerable.

It is not stopped from *starting* — it opens its own transaction fine, and every
statement not touching that key runs normally. One statement blocks, at one row.

Two consequences, both load-bearing:

**1. The stored response is always complete by the time the loser reads it.**
The second request is released only when the first *commits*, and that commit
already contains the `UPDATE transfers SET response_body` — same transaction.
There is no interleaving in which the replay path observes the `''` placeholder.

**2. If the first transaction rolls back, the second simply succeeds.** No
special handling. Its insert goes through and it takes the ordinary path.

### Locks are not a mutex

A mutex is one lock over a whole region — grab it and everyone waits. Postgres
locks are **per-row and per-index-entry**. Two transfers between different
accounts run in parallel and block nothing. Waiting happens only on genuine
collision: the same key, or the same row.

If `BEGIN` meant "everyone else waits," a payments system could process one
transfer at a time.

(Database-wide locks do exist — `ALTER TABLE` takes one. Ordinary inserts don't.)

---

## 5. Idempotency: attempt the write, handle the rejection

### Never check-then-insert

```
request A: SELECT → no row
request B: SELECT → no row       (A hasn't inserted yet)
request A: INSERT → succeeds
request B: INSERT → ?
```

The check was true when it ran and false by the time it was acted on. Moving the
two statements closer together doesn't help — the gap is inherent to using two
statements. The constraint is evaluated *at the moment of writing*, atomically,
with no window.

**Attempt the write, handle the rejection — don't ask permission.** That
inversion is the most interesting thing in this project.

Measured, not asserted: §10 records what happens when this rule is broken on
purpose. 48 of 50 requests failed.

### The rejection arrives as a SQLSTATE

Postgres labels every error with a five-character code called a **SQLSTATE**,
standardised by SQL itself and stable across versions and locales. `23505` is
`unique_violation`.

It is `errno`. In C you check `errno == ENOENT`; you do not parse the English out
of `strerror()`. Same discipline. The message text
(`duplicate key value violates unique constraint "transfers_idempotency_key_key"`)
is for humans and will change; the code will not.

Visible directly:

```
psql ledger
\set VERBOSITY verbose
INSERT INTO transfers (idempotency_key, amount, status, currency, response_body)
VALUES ('dupe-test', 100, 'succeeded', 'SGD', '{}');
```

Run it twice; the second prints the SQLSTATE alongside the message.

**The rejection is the mechanism working, not breaking.** A duplicate key means
"this caller already succeeded," so the correct response is the original body
with a success status:

| error | meaning | action |
|---|---|---|
| `23505` | already done | roll back, fetch stored body, return success |
| anything else | genuine failure | propagate |

### Why "any error" is not good enough

The same INSERT can fail on `CHECK (amount > 0)` with a negative amount, on a
dropped connection, on a deadlock, on a foreign key to an account that doesn't
exist. Treating all of them as "must be a retry" sends a request with a bad
amount off looking for a stored response that was never written — turning a
clean validation error into a correctness bug in the one mechanism this project
exists to demonstrate.

Catch `23505`. Only `23505`.

### The transaction is poisoned, and that forces the ordering

Once any statement inside a Postgres transaction fails, every subsequent
statement on it returns `25P02` (`in_failed_sql_transaction`) until it is rolled
back. So the replay path has a fixed order:

1. `tx.Rollback()`
2. `db.QueryRow(...)` — on `db`, **not** `tx`

Second reason for the same order, and the one that bites under load: an open
transaction holds a connection from the pool (§7). Fifty goroutines each sitting
on a dead transaction while trying to acquire a *second* connection for the
SELECT will drain the pool and wait on each other indefinitely. Release first,
then ask for the next one.

### `ON CONFLICT DO NOTHING` is a trap here

(`INSERT OR IGNORE` is SQLite; Postgres spells it `ON CONFLICT DO NOTHING`. The
syntax isn't the problem — the semantics are.)

**It swallows the collision silently.** No error, no row, no id. The code cannot
distinguish "I just inserted this" from "this already existed" — and those two
situations demand opposite behaviour.

The unique constraint is on `transfers.idempotency_key`. The `entries` table has
no such constraint, so nothing stops the loop from running:

```
BEGIN
INSERT INTO transfers (...)  → no error, no row, no id
   loop runs anyway → two more entry rows
COMMIT
```

If those rows get attached to the *original* transfer, it now has four entries:
−500, +500, −500, +500. **They sum to zero. Reconcile passes.** The books look
perfect and the account is down $10 on a $5 transfer.

Plain `INSERT` instead:

```
BEGIN
INSERT INTO transfers (...)  → ERROR: duplicate key value violates unique constraint
```

Error returned, function exits, loop never runs, nothing committed.

**The failure is the protection.** Same constraint either way — what changes is
whether you're told.

### Why `entries` needs no uniqueness of its own

It would be a bug. Account 1 might genuinely send 500 to account 2 twice, on two
separate legitimate transfers. Those rows are near-identical and both belong.
"The client already asked for this" is only a meaningful question at the transfer
level.

The `transfers` insert runs first — it has to, since entries need its id — so the
gatekeeper already sits at the only door.

| Concern | Mechanism |
|---|---|
| Same request sent twice | `UNIQUE` on `transfers.idempotency_key` |
| Partial write on any failure | one DB transaction |
| Entries coherent with each other | they sum to zero; `reconcile` checks it |

---

## 6. Duplication and drift

Storing one fact in two places means they can disagree — and nothing in the
database can then say which is right. A migration, a manual `UPDATE`, a bug in a
reversal path touches one and not the other.

Same argument as `0001-why-entries-not-columns`: derived or duplicated values
give extra ways to be wrong and no extra guarantee.

**Rejected on these grounds:** putting the idempotency key on `entries`. It would
have to appear on both rows of a transfer, so it can't be `UNIQUE` there.
`UNIQUE (idempotency_key, account_id)` would work mechanically, but now the key
is stored twice and has to agree with itself. Nothing gained.

**The principle isn't "never duplicate" — it's one fact, one authoritative
home.** A deliberate copy is fine: `response_body` repeats the id and amount as
text on purpose, because byte-identical replay matters more than avoiding the
repetition. The bad kind is duplication nobody decided on.

---

## 7. Connection pool as a correctness concern

`sql.DB` is a **pool** of already-open connections, not a single connection.
`BEGIN` checks one out and holds it until `COMMIT` or `ROLLBACK`.

Leak one and:

- that connection is gone from the pool permanently — nothing reclaims it,
  because from the client's view the transaction is still in progress
- Postgres still has the transaction open, **holding every lock it took**, so
  any other request touching those rows blocks indefinitely

Leak them steadily and eventually every connection is checked out. The next
`BEGIN` doesn't error — it **waits, forever**. The service stops responding, with
no error in the logs and a healthy-looking process.

This is why rollback-on-every-exit-path is reflex, not judgement — and why the
replay path in §5 rolls back *before* it asks the pool for anything else.

---

## 8. The placeholder, and replay vs re-render

`response_body TEXT NOT NULL`, and the point of storing it is that a retry
returns the original body byte-for-byte. That body contains the transfer's `id`
and `created_at` — neither of which exists until the `INSERT` has run.

**Resolved (decision 0002): insert `''`, then `UPDATE` the same row inside the
same transaction.**

```
BEGIN
  INSERT INTO transfers (... response_body = '') RETURNING id, created_at
  -- build the JSON in Go from those values
  UPDATE transfers SET response_body = $1 WHERE id = $2
  INSERT INTO entries ...
COMMIT
```

The `''` is not a lie the way it first appeared. It exists for microseconds
between two statements in a transaction that has not committed, and nothing
outside can observe it: a concurrent reader sees either no row at all or the row
with its body filled in. **There is no moment in the committed history of the
database where a transfer has an empty response body** — which is also why the
blocking behaviour in §4 is safe.

The cost, named in the README: `CHECK (response_body <> '')` isn't available,
because the intermediate state would violate it and Postgres evaluates `CHECK`
per statement. Only `UNIQUE`, `PRIMARY KEY`, `FOREIGN KEY` and `EXCLUDE` can be
deferred.

### Replay vs re-render

The distinction the whole column exists for:

- **Replay** returns the bytes the first caller received.
- **Re-render** builds a fresh response from current code and current data.

Re-render works until a deploy changes the response shape, at which point a
client retrying last week's transfer gets something different from what it
originally got. That also rules out `jsonb`, which parses the JSON and stores its
meaning — whitespace discarded, keys reordered. Excellent for querying, wrong for
a guarantee expressed in bytes.

Verified behaviour, 3 August:

```
run 1  15:27:59  →  {"id":35, …, "created_at":"…T15:27:59.796721+08:00"}
run 2  15:28:30  →  {"id":35, …, "created_at":"…T15:27:59.796721+08:00"}
```

The second call happened thirty seconds later and returned the earlier timestamp.
It could not have rebuilt that JSON. The bytes came out of `response_body`.

Two sequential runs prove the *logic*. They do not prove the *constraint* is what
holds the line rather than timing — that needs the 50-goroutine test.

**Since 4 August that test exists** (`TestConcurrentIdempotency`) and passes
under `-race`. Fifty goroutines, one key, one transfer row, two entries, fifty
byte-identical bodies. §10 records what happened when it was pointed at a
deliberately broken implementation, and at a deliberately broken schema.

---

## 9. What `reconcile` can and cannot catch

**Can:** later divergence. A manual `UPDATE` in psql to "fix" something, a
reversal path that posts one leg and dies, a migration that touches money rows.
Editing one entry breaks the group sum and reconcile exits non-zero.

**Cannot:** a transfer that was wrong from the start. Buggy code writing −5000
and +5000 sums to zero perfectly happily. Wrong amount, wrong account, fraud —
all invisible.

**Also cannot: duplicates.** §10's second experiment produced fifty transfer
rows for one idempotency key. Every one of them was internally perfect — two
entries, summing to zero — so `reconcile` returns nothing and exits clean while
the payer has been charged fifty times.

That is worth stating plainly because it is easy to assume the reconcile command
is a backstop for idempotency. It is not. **Duplication is not incoherence.**
Only the `UNIQUE` constraint sees it, and only at the moment of writing; there is
no after-the-fact check that recovers it.

This is a limit of any check internal to the system, not a flaw specific to this
design. Real reconciliation compares against an **external source of truth**.
This project deliberately does not, and the README says so.

---

## 10. Breaking it on purpose — which mechanism does which job

A test that has never failed is a test being trusted on faith. The implementation
and the schema were each sabotaged once, in separate runs, and the two results
demonstrate opposite failure modes.

The experiments differ by **one variable each**, which is what makes the results
attributable:

| | Go code | `UNIQUE` constraint | Data | Callers |
|---|---|---|---|---|
| **Experiment 1** | broken | present | correct | 48 errors — **loud** |
| **Experiment 2** | correct | dropped | 50 duplicates | 50 receipts — **silent** |

### Experiment 1 — break the code, keep the constraint

*(4 August)*

`InsertTransfer`'s plain `INSERT` was replaced with a check-then-insert: `SELECT`
the key first, replay if found, otherwise insert. The `23505` handler was deleted,
on the reasoning that with the check in front it should be unreachable. That
reasoning is exactly the bug.

Result:

```
transferCount  = 1     ← assertion silent
entryCount     = 2     ← assertion silent
48 of 50 bodies empty  ← assertion fired
```

**Prediction was wrong, and the reason is the finding.** I expected duplicate
transfer rows. There were none, because the `UNIQUE` constraint was still on the
table. The race happened — 48 goroutines checked, saw nothing, and attempted to
insert — and Postgres rejected every one of them.

So the data stayed perfect and 48 callers got a 500 instead of a receipt.

Reading the run more closely: goroutine 0 won and committed transfer 287.
Goroutine 26 is the only one absent from the error list — the single goroutine
whose `SELECT` happened to land *after* that commit, so it replayed correctly.
One out of forty-nine. **That ratio is the width of the race window, measured.**

### Experiment 2 — drop the constraint, keep the code correct

*(5 August)*

```sql
ALTER TABLE transfers DROP CONSTRAINT transfers_idempotency_key_key;
```

Nothing in Go changed. `store.go` was the working version: plain `INSERT`, no
check in front of it, `23505` handler intact.

Predicted beforehand: all fifty inserts commit. They did.

```
transferCount  = 50    ← assertion fired
entryCount     = 100   ← from psql, see below
errors         = none
```

Fifty transfer rows sharing one idempotency key, a hundred entries, and **not one
error from any goroutine**. Every caller received a clean, well-formed receipt
with its own id and timestamp. The `23505` branch never executed, because with no
constraint there was no `23505` to catch.

The correct code offered no protection whatsoever. **Idempotency was never in the
application** — the application only ever handled the *rejection*.

Three mechanical notes from the run, each worth keeping:

**The entry count had to come from psql.** `transferCount != 1` uses `Fatalf`,
which stops the test immediately, so the two later assertions never ran. That
ordering is deliberate (`Go.md` §14): the count assertion guards the
`SELECT id … WHERE idempotency_key = $1` below it, which would otherwise have
silently returned one row out of fifty and compared its entry count against 2.

**The first attempt returned a false pass.** Go caches test results and reasons
only about source files — it cannot see the database. The constraint was dropped,
nothing in Go changed, and `go test` reprinted the previous green result marked
`(cached)`. Every input this test actually depends on is invisible to that cache.
`-count=1` is mandatory for any experiment that changes the schema or the data.
Written up in `Go.md` §19.

**`\d` is a psql meta-command, not SQL.** A first attempt put `\d transfers`, a
`--` comment and the `ALTER TABLE` on one line; psql parsed the line itself,
doesn't treat `--` as a comment, and discarded everything after `\d transfers` as
"extra argument ignored". The `ALTER` never reached the server. Backslash commands
get a line to themselves.

### Putting the constraint back

```sql
ALTER TABLE transfers ADD CONSTRAINT transfers_idempotency_key_key
  UNIQUE (idempotency_key);
```

refuses while the duplicates are still in the table. The child rows go first
(`entries` has a foreign key to `transfers`), then the parents, then the
constraint.

That refusal is the same mechanism firing a third time: the database will not
accept a state that contradicts the rule, **including retroactively**. An
application-level check has no equivalent — it can only ever police writes made
after it was deployed.

Worth noting the cleanup ran `DELETE` on `entries`, which is legal only because
migration `0002` does not exist yet. Once the append-only trigger lands, this
experiment becomes unrepeatable without disabling it.

### The conclusion

Two jobs that are easy to conflate until you remove one at a time:

| | Job | Enforced by |
|---|---|---|
| `UNIQUE` constraint | duplicate rows cannot exist | **Postgres** |
| `23505` handling | turn a rejection into a replay | **Go** |

Break the Go and the money is safe; callers get loud, obvious 500s and someone is
paged within minutes. Break the constraint and every caller gets a clean 200 while
the payer is charged N times — no errors, no logs, nothing to notice until a
balance is wrong, and `reconcile` will not find it (§9).

**Loud failure versus silent one.** That is what putting the guarantee in the
database buys, and it is a better answer to "why not just check first?" than any
argument from principle, because it is a measurement.

### A side observation: id gaps

The first successful concurrency run produced transfer id **66**, when the last
hand-written transfer had been id 35. Around thirty ids consumed, one row
committed.

Postgres sequences are non-transactional: every goroutine that reached the INSERT
drew a fresh id, and the ones that rolled back kept theirs consumed. The count is
lower than 50 because only some goroutines got that far before the winner
committed; the rest were rejected outright.

Already named in the README as "IDs are unique but not gapless". This is the
receipt.