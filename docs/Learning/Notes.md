# Ledger Concepts

System-level notes: vocabulary, invariants, and the safety mechanisms.
Language-specific notes live in `go.md`.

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

This is why rollback-on-every-exit-path is reflex, not judgement.

---

## 8. Open loose end

`response_body TEXT NOT NULL`, and the point of storing it is that a replay
returns the original body byte-for-byte. That body almost certainly contains the
transfer's id — but the id doesn't exist until the `INSERT` has run.

Currently written as `''`, which is a placeholder and a lie.

Resolving it is Step 3, and the options differ in ways that matter: one quietly
changes the "no `UPDATE` on money rows" rule, another changes where ids come
from.

---

## 9. What `reconcile` can and cannot catch

**Can:** later divergence. A manual `UPDATE` in psql to "fix" something, a
reversal path that posts one leg and dies, a migration that touches money rows.
Editing one entry breaks the group sum and reconcile exits non-zero.

**Cannot:** a transfer that was wrong from the start. Buggy code writing −5000
and +5000 sums to zero perfectly happily. Wrong amount, wrong account, fraud —
all invisible.

This is a limit of any check internal to the system, not a flaw specific to this
design. Real reconciliation compares against an **external source of truth**.
This project deliberately does not, and the README says so.