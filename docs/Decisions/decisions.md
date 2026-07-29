# 0001 — Why movements are rows, not columns

**Status:** decided
**Date:** July 2026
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