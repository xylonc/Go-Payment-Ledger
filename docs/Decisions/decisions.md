# 0001 — Why movements are rows, not columns


**Applies to:** `transfers` / `entries` schema

## The decision

A transfer stores no account columns. It records *that* something happened —
id, idempotency key, status, amount, currency, stored response body, timestamp.
*Where the money moved* lives in a separate `entries` table: one row per account
touched, with a signed amount.

A $5.00 transfer from account 1 to account 2:

| transfer_id | account_id | amount |
|---|---|---|
| 7 | 1 | -500 |
| 7 | 2 | +500 |

The rule the system enforces: **the entries belonging to a transfer sum to zero.**

## What I reached for first

My first instinct was one row per transfer holding `from_account`,
`to_account`, `amount`. This is a real design and plenty of systems use it. It
was not obvious to me why a ledger would want anything else.

My second instinct was better: keep one row, but store *both* movements in it —
`-500` in one column and `+500` in another, rather than a single amount with an
implied direction. This was closer to right than I realised at the time.

## Why the first version fails

Ask whether the consistency check can ever fail.

With `from, to, amount`, the "sum of movements" is `-amount + amount`. That is
zero for every possible value of `amount`. Write 5000 where you meant 500 and
the check is still a contented zero. It isn't really a check — it's the number
0 in a costume.

The reason is that both numbers come from the same value. A redundancy check
only tells you something when the two things being compared can disagree.

## Why the second version works but has a ceiling

Storing `-500` and `+500` as two separate columns *does* give you two numbers
that can drift apart, so the check has something to do. That version is not
wrong. But it is the entries table flattened into a row, with the leg count
frozen into the schema at exactly two.

Two problems follow from the freeze:

**1. Real transfers aren't always two-legged.** Charge a $0.30 fee and there
are three movements — payer `-500`, payee `+470`, fee account `+30`. Still one
transfer, still sums to zero. The paired-column schema needs `account_3` and
`amount_3`, then a fourth pair for the next case. The entries table needs
another row.

**2. Every question this database gets asked is per-account.** Balance,
statement, reconcile — all of them are "what happened to *this account*."

```sql
-- entries
SELECT SUM(amount) FROM entries WHERE account_id = $1;
```

One WHERE clause, one index. With paired columns it becomes a UNION or an OR
across two columns, two indexes, and every new query has to remember to check
both. Getting one of them wrong is silent.

## What this buys the project

The invariant is expressible as SQL:

```sql
SELECT transfer_id
FROM entries
GROUP BY transfer_id
HAVING SUM(amount) <> 0;
```

Any transfer returned by that query is broken. That query is essentially the
whole `ledger reconcile` command. With account columns on the transfer row
there is nothing to sum, so the CLI would have nothing to check.

## What this does not buy

Entries do not catch a transfer that was wrong from the very start. The same
buggy code writing `-5000` and `+5000` sums to zero perfectly happily.

What the split does catch is *later* divergence — a manual `UPDATE` run in psql
to "fix" something, a reversal path that posts one leg and dies, a migration
that touches money rows. Editing one entry breaks the group sum and reconcile
exits non-zero on the next CI run. Editing an `amount` column with a derived
check beside it changes both together and looks fine.

This is a limit of any check internal to the system, not a flaw specific to
this design. Real reconciliation compares against an external source of truth.
This project deliberately does not, and the README says so.

## On the word "double"

Two isn't a magic number, it's the minimum. Money doesn't appear or vanish; it
leaves one place and arrives at another, so the smallest honest record of a
movement is two rows. The actual rule is that a transfer's entries sum to zero,
which permits three legs, or five. Double-entry is just the two-leg case. The
technique is documented back to 1494.

---

# 0002 — Why the database generates the timestamp

**Applies to:** `transfers.created_at`, `transfers.response_body`, `InsertTransfer`

## The decision

`created_at` is `TIMESTAMPTZ NOT NULL DEFAULT now()`. Postgres generates it.
Go never computes a time; it reads one back:

```sql
INSERT INTO transfers (...) VALUES (...) RETURNING id, created_at
```

The same is true of `id` — `GENERATED ALWAYS AS IDENTITY` means the application
*cannot* supply one even by accident.

## The alternative I considered

Mint both in Go. A UUID or ULID for the id, `time.Now()` for the timestamp.
The whole response body is then computable before the insert, and the whole
thing is one statement with no `RETURNING` clause. Stripe and most modern
services work roughly this way, so it isn't a fringe choice.

## Why I didn't

The id half of that is fine. The timestamp half hands the clock to the
application server, and *which* clock becomes a real question the moment there
is more than one.

Machine clocks drift — a crystal oscillator ticking slightly fast loses seconds
a day. NTP corrects for it by asking a time server and adjusting, but it can
only ever be approximately right: you cannot measure network delay exactly, so
you cannot correct exactly. Typical accuracy is single-digit milliseconds, not
zero.

So two application servers, both correctly synced, can still disagree by a few
milliseconds. A transfer that genuinely happened second can carry an earlier
timestamp than one that happened first, and `ORDER BY created_at` silently
returns the wrong order. It's rare, it only bites for events close together in
time — which is to say, it bites under load, and nowhere else.

`DEFAULT now()` sidesteps this entirely. Not because the database's clock is
*correct*, but because it's *single*. Ordering needs consistency, not accuracy.

This project runs on one Postgres node by design, so the strong version is free.
A system that had outgrown one database would have to make the other trade and
document "timestamps are approximate, do not order by them."

A detail worth knowing: `now()` in Postgres returns *transaction* start time,
not statement time. Every row written inside one transaction gets an identical
timestamp. For a ledger that's correct — the legs of one transfer happened
atomically, so they should be indistinguishable in time.

## What it costs: the response body can't be built first

The stored response body contains `id` and `created_at`. Neither exists until
the row does. But `response_body` is `NOT NULL`, so the insert needs *something*
in that column.

Three ways out:

**Generate the values in Go after all.** Rejected above.

**Make `response_body` nullable.** This gives away a real guarantee. `NOT NULL`
currently means *every transfer row has a replayable response*. Allow NULL and a
retry could find a row with nothing to replay, and the rule moves from the
database into my head.

**Insert a placeholder, then UPDATE the same row in the same transaction.**
Chosen.

```
BEGIN
  INSERT INTO transfers (... response_body = '') RETURNING id, created_at
  -- build the JSON in Go from those values
  UPDATE transfers SET response_body = $1 WHERE id = $2
  INSERT INTO entries ...
COMMIT
```

The `''` is not a lie the way it was before this change. It exists for the few
microseconds between two statements in a transaction that has not committed.
Nothing outside can observe it: a concurrent reader sees either no row at all
or the row with its body filled in. There is no moment in the committed history
of the database where a transfer has an empty response body.

The `UPDATE` is close to free — same row, same transaction, already locked and
already in memory.


## Why not rebuild the JSON on replay instead of storing it

Tempting — no second write, no placeholder, no constraint problem. The response
could be reconstructed from the columns on demand.

It fails across deploys. Add a field to the response, and a client retrying a
transfer from last week gets a response that differs from the one it originally
received. Storing the literal bytes is what makes it a *replay* rather than a
*re-render*.

That is also why the column is `TEXT` and not `jsonb`. `jsonb` parses the JSON
and stores its meaning — whitespace discarded, keys reordered. Excellent for
querying, wrong for a guarantee expressed in bytes.

## Does the UPDATE violate the append-only rule?

No, and the distinction matters.

`entries` is the money. It is append-only because a movement that occurred
cannot un-occur; corrections are new reversing rows, never edits. That rule is
enforced by trigger (migration 0002), not by discipline.

`transfers` is metadata about a request. Updating `response_body` once, before
commit, rewrites no visible history, because there is no visible history yet.
The trigger goes on `entries` only.

---

# 0003 — `InsertTransfer` returns the response body, not the id

**Applies to:** `internal/ledger/store.go`

## The decision

The signature is `(string, error)`. Both paths — first write and replay — return
the same thing: the JSON body. The caller cannot tell which happened, and does
not need to.

## What it was before

`(int64, error)`, returning the transfer id.

That was correct for the step it was written in. Step 2's job was "prove a row
lands and the entries sum to zero," and the id was the proof: print it, look it
up in psql, see two entries. It did its job.

Step 3 changed what the function is *for*. It is no longer "insert a transfer."
It is "give me the response for this idempotency key, writing it first if it
does not exist yet." That question's answer is a body.

## Why the id cannot stay

The caller is an HTTP handler that has to write bytes into a response. Given
only an id it would have to build the JSON itself — which means the JSON is
constructed in two places, the first-write path and the replay path, and they
can drift apart.

That drift is the exact failure 0002 exists to prevent. A deploy that changes
the response shape would make a retry return different bytes than the original
call did. Returning the stored body from one place makes the drift
unrepresentable rather than merely unlikely.

## What this costs

The id is no longer available to the caller as a separate value. It is inside
the JSON, so nothing is lost, but `GET /transfers/{id}` may want it in a more
convenient form. Deferred until the handlers exist and the need is real rather
than anticipated.

## Note on process

This was found by hitting a compile error, not by planning. That is the point of
building in steps that each run: a wrong signature surfaces in seconds instead
of being designed around for weeks.

---

# 0004 — The concurrency test generates a fresh key per run

**Applies to:** `internal/ledger/store_test.go`

## The decision

```go
key := fmt.Sprintf("concurrency-%d", time.Now().UnixNano())
```

Called **once**, before the goroutines launch. All fifty share that one variable,
so within a run every goroutine sends an identical key. Across runs the key is
different every time.

Two properties, and they are easy to confuse:

- **same key within a run** — that is the collision being tested
- **different key across runs** — that is what keeps the collision *unresolved*

## Why a hardcoded key silently ruins the test

Suppose the key were the literal `"concurrency-test-1"`. The first run behaves
correctly. Every run after that does something quite different:

The row from run 1 is already committed. All fifty goroutines attempt the insert,
all fifty hit `23505` immediately, all fifty roll back and replay. Now check the
assertions — one transfer row, two entries, fifty identical bodies. **All pass.**

The test goes green having exercised nothing. Every goroutine took the replay
path, which two sequential calls already proved on 3 August. The fifty goroutines
are decoration.

That is worse than a failing test. A failure tells you something; this tells you
you are safe while testing the easy case.

## Which of the two collisions matters

There are two ways a duplicate key can collide, and only one of them is hard:

**Retry after failure.** The first transfer already committed. The second insert
collides with committed data and is rejected instantly. Postgres has all the
information it needs.

**Two arriving simultaneously.** Nothing has committed. The second insert hits an
index entry belonging to an open transaction, and Postgres **cannot answer yet** —
if the first commits, the second is a duplicate; if it rolls back, the second is
legitimate. So the second request *blocks* until the question becomes answerable.

That blocking window is the one a check-then-insert leaves open, and it is the
only thing worth fifty goroutines. A reused key skips straight past it into the
easy case.

## The same failure as 0001

An assertion that cannot fail is not an assertion. With a reused key,
`transferCount != 1` is unfalsifiable for the same structural reason
`-amount + amount` is: the thing being checked is guaranteed by construction
rather than tested.

This turned out to be true in a second place as well. With the `UNIQUE`
constraint on the table, `transferCount` can *never* exceed 1 no matter how
broken the Go code is — the database refuses. Seeing that assertion fire at all
required dropping the constraint. Recorded in `docs/Learning/Notes.md` §10.

## What it costs

The table accumulates one transfer and two entries per test run. Real suites
either truncate between runs or use a throwaway database; neither is interesting
here and both are out of scope. Named in the README's limitations instead.

Assertions must therefore be scoped by key. `SELECT COUNT(*) FROM transfers`
counts every run ever performed; `WHERE idempotency_key = $1` counts this one.