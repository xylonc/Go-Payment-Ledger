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

Any transfer returned by that query is broken. That query is the first half of
the `reconcile` command. With account columns on the transfer row there is
nothing to sum, so the CLI would have nothing to check.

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

> **Amended by 0005.** The signature is now `(string, bool, error)`. What
> survives unchanged is the part that mattered: the *body* is identical on both
> paths and is constructed in exactly one place. What 0005 corrects is the
> sentence above — the caller now can tell which path ran, just not from the
> bytes. See 0005 for why that turned out to be worth a return value.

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

Resolved, now that they do exist: the handlers never needed it. `POST` writes
the body through untouched, and `GET /transfers/{id}` receives the id from the
URL rather than from the store. The anticipated need never materialised, which
is the argument for having waited.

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
required dropping the constraint. Recorded in `docs/Learning/Notes.md` section 10.

## What it costs

The table accumulates one transfer and two entries per test run. Real suites
either truncate between runs or use a throwaway database; neither is interesting
here and both are out of scope. Named in the README's limitations instead.

Assertions must therefore be scoped by key. `SELECT COUNT(*) FROM transfers`
counts every run ever performed; `WHERE idempotency_key = $1` counts this one.

---

# 0005 — The status code distinguishes a first write from a replay

**Applies to:** `internal/ledger/store.go`, `internal/httpapi/server.go`

## The decision

`InsertTransfer` returns `(string, bool, error)`. The bool is `replayed`. The
handler maps it to a status code and nothing else:

```go
status := http.StatusCreated   // 201 — this call wrote the row
if replayed {
    status = http.StatusOK     // 200 — this call returned a stored one
}
```

The response **body** is identical either way. Only the status line differs.

## The question that forced it

0003 says the caller cannot tell a first write from a replay, deliberately. But
an HTTP handler has to pick a number, and the two obvious numbers disagree: 201
for "I created something", 200 for "here is the thing you already made".

Three options. The one that looks most correct is not the one that decides it.

## Why 200-always is nearly right

The strong argument for collapsing both to 200 is not "the client can figure it
out from `created_at`" — it can't. A replaying client has no reference point; the
timestamp could be from thirty seconds ago or from a request that timed out five
milliseconds earlier, and nothing in the response says which.

The real argument is better than that: **the client should not need to know.** A
client that branches on created-versus-replayed is a client behaving differently
on retry, which is precisely the thing idempotency exists to eliminate. If the
distinction leaked into the body, that branch becomes possible to write.

## Why it is still wrong

That argument establishes the *client* does not need the distinction. It does not
establish that nobody does.

A replay is a real operational event. It means a caller did not receive the
response to its first attempt — a timeout, a dropped connection, a client giving
up a beat early. Note what it is *not*: a service that is down produces no
replays at all, because nobody got a response to retry. Replays are the signature
of the middle failure, where the write succeeded and the answer did not arrive.
That failure is invisible from the server's side. The request completed, the
transfer committed, the log line said 201.

Split the codes and the retry rate falls out of the access log for free. No
metrics library, no instrumentation. Somebody asks "are we timing out under
load?" and the answer is a `grep`. Collapse them and that signal does not exist,
and recovering it later means adding logging that a different integer would have
given away.

## Why the bool and not a field in the body

A `"replayed": true` field would change the response shape between the two paths,
which breaks the guarantee 0002 exists for. The bytes must be identical. The
status line sits outside the body and costs nothing.

## The failure mode this had while being written

The first version returned `true` on both success paths. It compiled, ran, and
would have reported a replay for 100% of traffic forever.

**A value that cannot vary carries no information.** This is now the third
instance of the same structural mistake in this project:

| | the thing that could not vary |
|---|---|
| 0001 | `-amount + amount`, always zero |
| 0004 | a hardcoded key, so every goroutine replays |
| 0005 | `true` on both paths, so the bool is a constant |

Worth noticing that no test would have caught it. Every existing assertion is
about bodies and row counts; nothing looks at the bool, and there is no input
that makes a constant differ.

## On the error path the bool is false

```go
return "", false, fmt.Errorf("replay stored response for key %q: %w", ...)
```

That branch is reached *on* the replay path, so `true` looks more honest. It
isn't. When `err != nil` the other returns are not defined to mean anything, and
zero values are the convention because they are the least likely to be mistaken
for a real answer if a caller breaks that contract.

Concretely: a handler that logged the bool before checking the error would, with
`true` there, count failed database lookups as successful replays — inflating
exactly the metric the bool was added to produce. With `false` it undercounts by
one, which is what it should do, because no replay was served.

## Naming

`replayed`, not `duplicateKey`. The name describes the *outcome* — a stored
response was returned — rather than the *mechanism* that produced it. The error
branch above is exactly a case where the mechanism fired and the outcome did not
happen, so a name pointing at the mechanism would be wrong there.

## What it costs

The status code is not stored alongside `response_body`, so it is not strictly
part of the replayed artifact. Today that is harmless: every transfer is a
success and the first-write code is always 201, so storing it would be storing a
constant. If `failed` ever becomes reachable, this needs revisiting. Named in the
README.

---

# 0006 — "Not found" is not an error

**Applies to:** `internal/ledger/store.go`, `internal/httpapi/server.go`

## The decision

Read functions return a bool alongside the value:

```go
func GetTransfer(db *sql.DB, id int64) (Transfer, bool, error)
func GetBalance(db *sql.DB, accountID int64) (int64, bool, error)
```

The store catches `sql.ErrNoRows` and converts it into `found = false` with a
**nil** error. Three outcomes, cleanly separated:

| err | found | meaning | status |
|---|---|---|---|
| non-nil | false | the query failed | 500 |
| nil | false | no such row | 404 |
| nil | true | here it is | 200 |

The middle row is the point. A request for transfer 999999 is a perfectly
successful query that matched nothing. Nothing went wrong, so nothing should
travel in the error return.

## Why two outcomes are not enough

404 and 500 say very different things. 404 is the client asking for something
that isn't there — expected, routine, their problem. 500 is "we broke" and should
page someone.

Collapse them and you get one of two bad results. Return 500 for a missing
transfer and every typo'd URL looks like an outage. Return 404 when the database
is genuinely down and a real failure becomes invisible to monitoring.

## Why the handler does not inspect the error itself

`errors.Is(err, sql.ErrNoRows)` in the handler would work. It would also mean
`internal/httpapi` imports `database/sql` vocabulary in order to know what a 404
is — storage detail leaking into the layer that is supposed to know only HTTP.

The boundary that is actually being defended:

```
internal/ledger    imports database/sql and pgconn.  Speaks SQL.
internal/httpapi   imports net/http and encoding/json.  Speaks HTTP.
```

`httpapi` does hold a `*sql.DB`, because it has to pass the pool along. Holding a
handle is not the same as interpreting the database's error vocabulary. What it
must not contain is `sql.ErrNoRows` or anything from `pgconn`.

## Why not infer it from the value

The tempting shortcut is `if t.ID == 0` in the handler. Rejected for the same
reason as matching on an error's message text instead of its SQLSTATE
(`Go.md` section 11).

Zero is what you get from a row that wasn't found — and also from a field that
was never scanned, a NULL column, or a struct nobody populated. The signal is
indistinguishable from an accident. `sql.ErrNoRows` is the database *telling* you
the query matched nothing, and cannot be produced by anything else.

It also carries a hidden dependency: the check only works because `id` is
`GENERATED ALWAYS AS IDENTITY` starting at 1. Nothing records that, and if the id
scheme ever changed the check would break silently.

**Do not reconstruct downstream what was known upstream.** The store saw
`ErrNoRows`; throwing that away and having the handler guess from a zero field is
strictly worse information.

## This pattern was already here

`InsertTransfer` has done exactly this since step 3, without it being named:

| | database signal | caught in | handler sees |
|---|---|---|---|
| `InsertTransfer` | SQLSTATE `23505` | `store.go` | `replayed = true` → 200 |
| `GetTransfer` | `sql.ErrNoRows` | `store.go` | `found = false` → 404 |
| `GetBalance` | `sql.ErrNoRows` | `store.go` | `found = false` → 404 |

The handler's `err != nil` check means one thing in all three: **something
genuinely broke.** Every expected-but-unusual outcome has already been converted
to a bool before it arrives.

## The other axis: validation is not error translation

Worth separating, because both live in the handler's first thirty lines and they
are not the same thing.

| | validation | error translation |
|---|---|---|
| when | before any query | after a query |
| input | the decoded request | a `database/sql` or `pgconn` error |
| lives in | handler | store |
| examples | `from != to`, `amount > 0` | `23505`, `sql.ErrNoRows` |

Validation belongs in the handler because it is a statement about **intent**, and
the database cannot see intent. A self-transfer — `from_account_id` equal to
`to_account_id` — violates no integrity rule whatsoever: two entries, real
accounts, positive amount, sums to zero. `reconcile` would pass it. It is a
well-formed record of nothing happening, and only the layer that knows what a
client meant can reject it.

## What `GetBalance` needs that `GetTransfer` doesn't

`SUM` over zero rows returns **NULL**, not 0, and NULL will not scan into an
`int64`. Hence `COALESCE(SUM(amount), 0)`.

More importantly, the aggregate always returns a row, so it produces no
`ErrNoRows` and cannot tell you whether the account exists. An account that was
never created and an account with no entries are indistinguishable — both would
report a balance of 0. So the existence check is a separate query:

```sql
SELECT 1 FROM accounts WHERE id = $1        -- ErrNoRows → found = false
SELECT COALESCE(SUM(amount), 0) FROM entries WHERE account_id = $1
```

`SELECT 1` because the question is only whether the row exists; the presence of
a row *is* the answer, and no column needs reading.

**Two statements, and this is not the check-then-insert mistake.** That pattern
is dangerous because the check informs a **write**, and the window between them
is where another writer changes the world the write lands on. Here both
statements are reads. Nothing is decided and then acted upon. If an account is
created between them, the worst case is a balance that was accurate a
millisecond ago — true of any balance the instant it is sent.

The real cost is smaller and worth naming: the two reads happen in separate
implicit transactions and so see slightly different snapshots. One transaction
around both would fix it. Named in the README.

## What it costs

Every read function grows a third return value, and every call site grows a
second `if`. The alternative is a sentinel error of the project's own —
`ledger.ErrNotFound` — which reads more naturally at the call site but puts
"not found" back in the error channel, where the whole argument above says it
does not belong.

---

# 0007 — The currency whitelist exists in two places, on purpose

**Applies to:** `migrations/0001_init.sql`, `internal/httpapi/server.go`

## The decision

The allowed currencies are written down twice:

```sql
currency CHAR(3) NOT NULL CHECK (currency IN ('SGD', 'USD', 'MYR'))
```

```go
var allowedCurrencies = map[string]bool{"SGD": true, "USD": true, "MYR": true}
```

One `CHECK` per table — `accounts`, `transfers`, `entries` — because all three
are independently writable and a constraint on one says nothing about the others.

## Why the constraint cannot be the only one

Obvious, and already measured. `Notes.md` section 10, experiment 2: correct Go, dropped
constraint, fifty duplicate transfers and not one error. The application only
ever handled the *rejection*; it never produced one.

The same applies here. A migration, a psql session, a `COPY`, a second service —
none of them run this Go. If the list lives only in the application, then
whatever wrote `'xyz'` into the column simply did not consult it.

## Why the map is not redundant

It turns a 500 into a 400. Without it, a bad currency reaches the `CHECK`, comes
back as a generic error, and the handler reports an internal failure for what is
plainly a malformed request. The database gives the guarantee; the handler gives
a usable answer.

## Why the duplication is the safe kind

`Notes.md` section 6 says the principle is not "never duplicate" but **one fact, one
authoritative home**. The database is unambiguously the authority here, and that
settles which direction drift can go.

If the two lists disagree, the map rejects a currency the database would have
accepted — a false 400. Annoying, immediately visible, harmless. The reverse
drift is impossible: anything the map wrongly admits still meets the `CHECK`.

That is a strictly better position than the `response_body` duplication already
accepted in 0002, where both copies are load-bearing.

## The claim above went false, and that is the interesting part

Recorded rather than quietly fixed, because it falsified the section it sits
under.

For several days `migrations/0001_init.sql` allowed `('SGD', 'USD', 'MYR')` while
the Go map allowed `SGD`, `USD`, `EUR`. So the two lists had drifted in **both**
directions at once: `EUR` passed the map and was then rejected by the `CHECK`,
producing exactly the 500 the map exists to prevent, while `MYR` would have been
accepted by the database and rejected by the map.

Resolved 6 August by changing the map to `MYR`, which matches the schema and
needed no migration.

The argument in the section above is not wrong — but it quietly assumed the
schema's list is a *superset* of the map's, and once that assumption breaks so
does the guarantee. **"Drift can only go one way" is a claim about a specific
pair of lists, not a property the design confers.** Nothing checks it, and
nothing can while the fact lives in two files.

That is also the strongest available argument for the `currencies` table below:
not that duplication is inelegant, but that this section's central claim has
already been falsified once by an ordinary editing mistake.

## What was rejected

**Generating the migration from the Go list.** Removes the drift and buys a build
step, a generated file, and a `go generate` most readers will not run. Wrong
trade at this size.

**A `currencies` table with a foreign key from each currency column.** This is
the right answer for a real system: one authoritative home, adding a currency is
an `INSERT` rather than a migration and a deploy, and the handler either queries
it or caches it at startup. It costs a query per request or a cache that can go
stale. Out of scope, and named in the README rather than left to look like an
oversight.

## What it costs

Adding a currency requires editing two files and running a migration. Whoever
does it must know the second place exists — which is what this section is for,
and which is not sufficient, as the drift above demonstrates.

---

# 0008 — What `reconcile` checks, and where the checks live

**Applies to:** `internal/ledger/reconcile.go`, `cmd/reconcile/main.go`

**Status:** verified 6 August. Both checks observed firing against deliberately
corrupted data and staying silent against clean data, with the exit code checked
at both values. `Notes.md` section 11. Test 4 automates this.

## The decision

`reconcile` is a second binary. It runs two checks, prints what they found, and
exits non-zero if either found anything. It repairs nothing.

```go
func Unbalanced(db *sql.DB) ([]Discrepancy, error)
func TransfersWithoutEntries(db *sql.DB) ([]int64, error)
```

```sql
-- 1. entries that do not cancel
SELECT transfer_id, SUM(amount)
FROM entries GROUP BY transfer_id HAVING SUM(amount) <> 0;

-- 2. transfers with no entries at all
SELECT t.id FROM transfers t
WHERE NOT EXISTS (SELECT 1 FROM entries e WHERE e.transfer_id = t.id);
```

## Why the second check is not optional

The first query cannot see the corruption the second one catches, and the reason
is structural rather than incidental. `GROUP BY transfer_id` emits one row per
group *that has rows*. A transfer whose entries have all been deleted produces no
group, so `HAVING` never evaluates against it. It is not that the sum comes out
wrong — there is no sum, and no row, and nothing to filter.

The corruption is reachable today with one statement:

```sql
DELETE FROM entries WHERE transfer_id = 7;
```

The foreign key prevents deleting a transfer that still has entries. It says
nothing about deleting the entries and leaving the transfer. What remains is a
row asserting that $5 moved, with no record of it moving, and a
`GET /transfers/7` that answers cheerfully.

**Two checks, because one invariant does not imply the other.** "Every group sums
to zero" and "every transfer has a group" are separate statements, and a system
can satisfy the first while violating the second.

Confirmed rather than reasoned: run 4 in `Notes.md` section 11 deleted both entries of a
transfer and produced exactly one line of output, from the second check. The
first said nothing.

## Why this cannot be a constraint

`CHECK` sees one row. The zero-sum rule is about a *set* of rows, so there is no
declarative form of it — which is precisely what `reconcile` is for. It is the
home for invariants the schema cannot express.

The entry-less check is in the same category but for a different reason. "Every
transfer has at least one entry" is momentarily false inside *every* legitimate
write: the transfer row must exist before its entries can reference it. Enforcing
it would need a deferred constraint trigger firing at commit — real machinery for
a case that only arises from tampering.

## Why currency agreement was considered and rejected

Both tables store `currency` independently. Nothing ties them together, so a
transfer row saying `500 SGD` can carry entries saying `-500 USD / +500 USD`. It
sums to zero. Every foreign key and every `CHECK` is satisfied. Both checks above
pass it.

Today `store.go` makes this unrepresentable by construction — the entries loop
passes the transfer's own `currency` variable, so there is no variable that could
differ. But experiment 2 already demolished that class of reasoning: correct Go
code is not a guarantee, and a migration or a psql session has never read the
loop.

So the exposure is real. It was still rejected **as a reconcile check**, because
unlike the two above, this one *is* expressible declaratively:

```sql
ALTER TABLE transfers ADD UNIQUE (id, currency);
ALTER TABLE entries ADD FOREIGN KEY (transfer_id, currency)
    REFERENCES transfers (id, currency);
```

A composite foreign key rejects the mismatched entry at the moment of writing,
against every writer, including psql.

Putting it in `reconcile` instead would be choosing after-the-fact detection over
a guarantee the database can hold — the same trade this project spends its entire
idempotency argument rejecting. **The test for whether something belongs in
`reconcile` is not "is it important" but "can the schema refuse it".**

Not built yet. Named here so that its absence is a decision rather than an
oversight.

## Why the SQL lives in `internal/ledger`

`cmd/reconcile` speaks CLI — `log`, `os.Exit`, printing. `internal/ledger` speaks
SQL. Same boundary that keeps `pgconn` out of `httpapi` (0006), applied to a
third caller.

The concrete payoff is test 4. With the queries in `internal/ledger`, the test
calls the functions directly and asserts on the returned slices, alongside
`store_test.go`. With them in `main`, the only way to test the command is to
build the binary, run it as a subprocess and inspect its exit code.

`main` is left with: open the pool, call two functions, print, choose a number.

## The return types are different on purpose

`Unbalanced` returns `[]Discrepancy` — a two-field struct, because the sum is
worth reporting. `transfer 34 entries sum to 100, want 0` tells someone at 3am
which direction the books are off and by how much; `transfer 34` does not.

`TransfersWithoutEntries` returns `[]int64`. There is one value per result and no
second field to carry, so a struct would be a field wearing a costume.

**A map was rejected.** `map[int64]int64` fits the first case exactly, and Go
deliberately randomises map iteration order — so running `reconcile` twice on the
same broken database would print the same discrepancies in two different orders.
For output someone diffs or pastes into a ticket, that is a real cost for no gain.
A slice has a fixed order. (The order itself is whatever Postgres returns, which
is its own non-guarantee; `ORDER BY transfer_id` is the honest fix if it ever
matters.)

## Exit codes

Three outcomes, two codes:

| situation | meaning | exit |
|---|---|---|
| a query failed | the check did not run — nothing is known about the ledger | non-zero |
| ran, found rows | the check ran, the books are broken | non-zero |
| ran, no rows | the check ran, everything balances | 0 |

CI only distinguishes zero from non-zero, so the first two collapse. The
*messages* must not: "could not reach the database" and "eight transfers do not
balance" call for entirely different reactions, and only the text carries that.

A failed query is therefore an `error` return, handled with `log.Fatalf` at the
call site. Discrepancies are not errors — they are the successful result of a
check that had something to report. Same separation as `found` in 0006: the error
channel means *something broke*, and the answer travels beside it.

## Both checks run before anything exits

`log.Fatal` exits immediately. Using it for discrepancies would mean the first
check's findings suppress the second's, and whoever is fixing the ledger
discovers the second problem only after fixing the first and re-running.

So each loop sets a `clean` flag and the exit decision happens once, at the end.
Adding a third check later touches neither the flag nor the ending.

## The mistake this had while being written

The first version declared `clean := true` and never assigned `false` anywhere.
It compiled, ran, and exited 0 on every possible input including a fully
corrupted ledger.

**A value that cannot vary carries no information.** Fourth instance:

| | the thing that could not vary |
|---|---|
| 0001 | `-amount + amount`, always zero |
| 0004 | a hardcoded key, so every goroutine replays |
| 0005 | `true` on both paths, so the bool is a constant |
| 0008 | `clean` never set false, so the exit code is a constant |

Worth noting what would and would not have caught it. Not the compiler, not
`go vet`, and not a run against a healthy database, which exits 0 and looks
exactly right. Only a run against a deliberately corrupted one can distinguish a
working check from a constant — and section 11 records a run where the corruption
silently failed to apply and the output was indistinguishable from success.

## What it costs

Two queries per run over the full `entries` and `transfers` tables, with no index
support for either. Fine at this size, and `reconcile` is deliberately not in the
request path — it is a cron job or a CI step. At volume both would need scoping to
a time window, which introduces the question of what the window's lower bound
means and whether anything older is ever re-checked. Not answered here.

The command also cannot repair. Correcting a ledger means posting reversing
entries, which is a business decision about what *should* have happened — not
something a detector should decide alone.