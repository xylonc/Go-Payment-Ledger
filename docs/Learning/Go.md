# Go — Learning Notes

Language reference, written for someone coming from Python and C.
Domain concepts live in `ledger-concepts.md`.

---

## 1. Project layout

```
~/projects/ledger/
  go.mod                     module github.com/xylonc/Go-Payment-Ledger
  go.sum                     checksums for every dependency
  cmd/ledger/main.go         package main   — the program that runs
  internal/ledger/store.go   package ledger — the actual work
  migrations/0001_init.sql
  docs/
```

### `cmd/`

A Go program starts at `func main()`, exactly like C. `cmd/<name>/` holds entry
points; each folder under it builds into its own executable named after the
folder:

```bash
go build ./cmd/ledger      # produces ./ledger
```

Most projects end up with more than one program. This one will: the HTTP server,
and the `ledger reconcile` CLI. Two folders under `cmd/`, one shared codebase
underneath.

`main()` should stay short — read config, open the database, start the server.

### `internal/`

The one bit of real magic: **the compiler refuses to let anyone outside your
module import from a folder named `internal`.** Not a convention — an actual
compile error on their machine.

Why it matters in Go specifically: **an import path is a URL.** `go.mod` says
`module github.com/xylonc/Go-Payment-Ledger`, so anyone can write

```go
import "github.com/xylonc/Go-Payment-Ledger/ledger"
```

and `go get` pulls it straight from GitHub. No publishing step, no PyPI
equivalent. Push to a public repo and every package in it is importable by the
world, immediately — which makes every exported name a promise.

`internal/` is the escape hatch. Anything outside it is a public API; anything
inside is yours to rename and restructure freely.

Python has no equivalent — the `_helper` underscore is convention only, and
nothing stops you importing it anyway.

---

## 2. Packages

**A package is a folder, not a file.** Every `.go` file in a folder belongs to
the same package.

```
internal/ledger/store.go     package ledger
internal/ledger/balance.go   package ledger   ← same package, no import needed
cmd/ledger/main.go           package main     ← different folder, different package
```

Files in the same package call each other's functions freely.

**Two rules:**

1. Package name matches the folder name. (Not compiler-enforced, but universal.)
2. Exception: `package main` + `func main()` = build an executable, not a
   library. That's why `cmd/ledger/main.go` says `package main` even though its
   folder is called `ledger`.

Crossing packages needs an import, then a prefix:

```go
import "github.com/xylonc/Go-Payment-Ledger/internal/ledger"

ledger.InsertTransfer(...)   // package name, then function
```

The import path is the folder path from the module root. **The prefix is the
package name, not the folder name** — they match by convention, but it's the
`package ledger` line at the top of the file that decides it.

### Exported vs unexported

**Capitalisation is the access modifier.** There is no `public` keyword.

```go
func InsertTransfer(...)   // visible to other packages
func insertTransfer(...)   // visible only within this package
```

Applies to struct fields too — `AccountID` is exported, `accountID` is not.

Three scopes, but only two involve a decision:

| | case | why |
|---|---|---|
| local variables (`id`, `createdAt`, `bodyJSON`) | lowercase | function-scoped; exporting is meaningless |
| `InsertTransfer`, `Entry`, `Entry.AccountID` | Capital | another package uses them |
| `transferResponse` | lowercase | internal to `package ledger` |

Default to lowercase. Exporting is a commitment other code can depend on.

**This rule has no exceptions, including for the standard library.** See §12 —
`encoding/json` can only serialise exported fields, not because JSON is special,
but because `encoding/json` is just another package obeying the same rule.

---

## 3. Imports

```go
import (
	"database/sql"                    // stdlib — no domain
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5/stdlib"  // third party — has a domain
)
```

**No dots, no hostname → standard library**, shipped with Go, nothing to
download, nothing in `go.mod`. `fmt`, `os`, `net/http`, `context`, `errors`,
`testing`, `time`, `encoding/json`.

Anything starting with a hostname is fetched from the internet and recorded in
`go.mod`.

Roughly Python's `import json` vs `pip install requests` — except Go puts the
download URL directly in the import line instead of using a package index.

Read the stdlib source: `ls $(go env GOROOT)/src/database/sql/`. It's ordinary
Go and unusually readable.

**Go refuses to compile an unused import.** Not a warning — an error.

### Blank imports — importing for side effects

```go
import (
	"database/sql"
	_ "github.com/jackc/pgx/v5/stdlib"
)
```

That underscore is the **blank identifier** again (§6). It says: *I know I never
type `stdlib.` anywhere, import it anyway.*

Why you'd want that: `database/sql` contains no Postgres code (§11). A driver
package registers itself with `database/sql` when its initialisation code runs,
and importing it is what makes that happen. You want the registration, not the
name.

Without the blank import, `sql.Open("pgx", ...)` compiles fine and fails at
runtime with an unknown-driver error. Knowing this pattern is the difference
between a five-second fix and an hour.

### `go.mod` and `go.sum`

- **`go.mod`** — module path, Go version, and your *direct* dependencies.
- **`go.sum`** — cryptographic checksums for every module in the build,
  including ones you never named yourself. Go refuses to compile a package it
  can't verify against a recorded hash.

Symptom of drift between them:

```
missing go.sum entry for module providing package github.com/jackc/puddle/v2
```

That's a transitive dependency — something your dependency depends on. Fix:

```bash
go mod tidy
```

which walks every import in your source, adds what's missing to both files, and
drops what nothing imports anymore. Reach for it whenever imports and `go.mod`
have gone out of sync.

---

## 4. Structs

Effectively a C struct: a record with named fields.

```go
type Entry struct {
	AccountID int64
	Amount    int64 // signed, minor units
}
```

- Type name after `type`; field name comes **before** its type (reverse of C).
- No inheritance, no constructors, no `public`/`private` keyword.
- Assignment **copies** the struct — `a = b` gives an independent value.

Creating one:

```go
e := Entry{AccountID: 1, Amount: -500}
e.Amount                                  // field access
```

Not a class. It holds data. Methods can be attached later, but Go has no object
system.

### Composite literals

Build the value and its contents in one expression:

```go
body := transferResponse{
	ID:        id,
	Status:    "succeeded",
	Amount:    amount,
	Currency:  currency,
	CreatedAt: createdAt,
}
```

Field names are optional — `Entry{1, -500}` compiles — but omitting them means
*positional* order, which breaks silently if the struct is ever reordered.
Always name them for money.

`:=` declares and initialises in one step, so **don't also write
`var body transferResponse` above it.** That's two declarations of the same name
and gives `no new variables on left side of :=`.

### Struct tags

A string literal after the field type. Metadata, read at runtime by whichever
package cares:

```go
type transferResponse struct {
	ID        int64     `json:"id"`
	Status    string    `json:"status"`
	Amount    int64     `json:"amount"`
	Currency  string    `json:"currency"`
	CreatedAt time.Time `json:"created_at"`
}
```

**Backticks, not quotes** — a raw string (§13), so backslashes aren't escapes.

They exist here because two conventions collide: Go wants `CreatedAt`
(MixedCaps, exported), JSON wants `created_at`. The tag bridges them. Without
tags you'd get `{"ID":1,"CreatedAt":...}` — valid, but not idiomatic JSON.

**Nothing checks that a tag is sensible.** Cross two of them and you'll
serialise the currency under the key `status`, with no error at compile time or
runtime. Read them carefully; nothing else will.

---

## 5. Slices

An ordered, growable list of one type. Written `[]T`.

```go
entries := []Entry{
	{AccountID: 1, Amount: -500},
	{AccountID: 2, Amount: 500},
}
```

The outer `[]Entry{...}` is the list; each inner `{...}` is one `Entry` — no need
to repeat the type name, Go infers it from the slice.

Python's list, C++'s vector, Java's ArrayList. Unlike a Python list it is
**homogeneous** — checked at compile time. Unlike a C array, its length isn't
baked into the type, so `[]Entry` holds two today and three tomorrow with no
signature change.

("Slice" because under the hood it's a resizable view onto a fixed array. Rarely
matters in practice.)

```go
len(entries)     // 2
entries[0]       // zero-indexed like C
```

### Maps, and why not used here

```go
m := map[int64]int64{1: -500, 2: 500}
```

Python's dict. Rejected for entries because:

1. **Keys are unique** — a transfer touching the same account twice would
   silently lose a movement. An accidental constraint the table doesn't have.
2. **Iteration order is deliberately randomised.** Range twice, get two orders.
3. Only two values per item; an entry row has more columns than that.

---

## 6. Loops

Go has exactly one loop keyword, wearing four shapes:

```go
for i := 0; i < 10; i++ { }     // C-style
for i, v := range entries { }   // range
for x < 10 { }                  // while loop
for { }                         // infinite
```

No `while`, no `do`. `for` with only a condition *is* while.

### `range`

Yields **two** values per iteration — like Python's `enumerate`:

- over a slice: index, value
- over a map: key, value
- over a string: byte position, character

```go
for _, entry := range entries {
	// entry is one Entry
}
```

**`_` is the blank identifier** — "give me this and throw it away." Needed
because **Go refuses to compile a function with an unused variable** (a hard
error, not a warning), so declaring `i` and ignoring it won't build.

Same use when discarding a return value:

```go
_, err = tx.Exec(...)   // don't care about the result object
```

**Gotcha:** `entry` is a **copy**, not a reference into the slice. Modifying it
inside the loop changes nothing.

**Watch your braces.** A statement that has nothing to do with the loop variable
does not belong inside the loop. Running one `UPDATE` per entry works with two
entries and is wrong with fifty.

---

## 7. Variables

```go
var id int64            // declare, zero value (0)
id := int64(5)          // declare + assign, type inferred
id = 7                  // plain assignment to something that exists
```

**`:=` is short variable declaration** — creates the variable and infers its type
from the right-hand side. The most common Go syntax there is.

Rules:

- `:=` the first time a name appears in a scope; `=` after that.
- `:=` twice on the same name in one scope → `no new variables on left side of :=`.
- `:=` only works **inside a function**. Package level requires `var`.
- Mixed is fine if **at least one** name on the left is new:

```go
tx, err := db.Begin()        // both new
rows, err := tx.Query(...)   // rows new, err reused — legal
```

**Use `var` when there's nothing to infer from** — e.g. a variable that must
exist before something writes into it:

```go
var id int64
var createdAt time.Time
err = tx.QueryRow(...).Scan(&id, &createdAt)   // Scan needs somewhere to write
```

**No semicolons.** Go inserts them automatically at line ends; typing them is a
C reflex to unlearn.

---

## 8. Functions and multiple returns

```go
func InsertTransfer(db *sql.DB, key string, currency string, amount int64, entries []Entry) (int64, error)
```

- `func` is the keyword (Python's `def`).
- Parameters are `name type` — reversed from C.
- Return types go in parens after the parameters.
- **Multiple return values** are native, no tuple needed.

`*sql.DB` is a pointer, same `*` as C. `&x` takes an address, same as C.

---

## 9. Errors are values

**Go has no exceptions. Nothing is thrown.** A function that can fail returns its
failure alongside its result, and the caller checks it by hand:

```go
tx, err := db.Begin()
if err != nil {
	return 0, err
}
```

- **`nil`** = "nothing here", Go's null.
- **`err != nil`** = something went wrong.
- `return 0, err` — a useless value plus the error; the caller decides.
- `return id, nil` — success. `nil` in the error slot means "no error."

**Every fallible call gets its own check.** This is the most repetitive thing
about Go. The trade: every failure path is visible on the page instead of hidden
in a stack unwind. For a ledger, that's the right trade.

**Go requires a return on every path** — a missing one is a compile error
(`missing return`).

### `if` with a statement

`if` takes an **optional statement before the condition**, separated by a
semicolon — the one place you do type one:

```go
if err := db.Ping(); err != nil {
	log.Fatal(err)
}
```

Reads as two things: run `db.Ping()` and store the result in a new `err`; then
test `err != nil`. Mechanically identical to writing it on two lines.

**The difference is scope.** That `err` exists only inside the `if` and its
`else` branches — after the closing brace it's gone. Which means every scoped
check gets a *fresh* `err`, so you can write ten in a row and never hit
`no new variables on left side of :=`.

**When you can't use it:** when you need the value afterwards.

```go
db, err := sql.Open(...)   // db must outlive the if
if err != nil {
	log.Fatal(err)
}
defer db.Close()
```

Rough rule: call returns *only* an error → one-liner. Call returns a value you
need → separate lines.

The same optional-statement form works on `for` and `switch`.

---

## 10. `defer`

Schedules a call to run **when the function returns — by any path**: early
return, normal return, or panic. Python's `finally` without needing a block.

```go
tx, err := db.Begin()
if err != nil {
	return 0, err        // no tx exists — nothing to roll back
}
defer tx.Rollback()      // tx is valid from here on
```

**It knows nothing about errors.** It runs unconditionally. On the success path
`Commit` has already ended the transaction, so the deferred `Rollback` returns
`sql.ErrTxDone` and is ignored — harmless.

**Placement rules:**

- **After** the error check. If `Begin` failed, `tx` is `nil` and calling a method
  on it panics.
- **Immediately** after. The danger is a `return` sitting between `Begin` and the
  `defer` — that path would exit with the transaction open and the connection
  leaked. Putting it on the very next line makes that impossible by construction
  rather than by vigilance.

---

## 11. `database/sql`

Standard library, and it contains **no Postgres**. It's an interface — `sql.DB`,
`sql.Tx`, `QueryRow`, `Exec` — defined in terms of a driver supplied separately.
Go ships the shape; you plug in the database (registered via a blank import, §3).

So `store.go` needs only `database/sql`. The driver is imported once in
`main.go`.

### `sql.Open` does not open anything

The name is a historical accident. `sql.Open` validates the driver name, parses
the connection string, and returns a `*sql.DB`. **No socket is opened. No server
is contacted.** With Postgres switched off entirely, that call still succeeds.

`*sql.DB` is **not a connection — it's a pool.** It creates connections lazily,
hands them out when a query needs one, takes them back afterwards, and reuses
them. The first real connection is dialled when something actually needs the
database.

So the error from `Open` proves nothing about credentials, host, or database
name. `Ping` is what forces the issue:

```go
db, err := sql.Open("pgx", "postgres:///ledger?host=/var/run/postgresql")
if err != nil {
	log.Fatal(err)
}
defer db.Close()

if err := db.Ping(); err != nil {
	log.Fatal(err)
}
```

`Ping` checks out a connection, confirms the server answers, returns it. It
turns "misconfigured" from a mystery failure three functions deep into a clear
error on line one.

(That connection string uses the unix socket, which is what makes peer auth work
— the same mechanism as a bare `psql ledger`. No password because there isn't
one; the OS vouches for you.)

This is also why functions take a `*sql.DB` rather than a connection. You pass
the pool around and every `Begin`/`Query`/`Exec` borrows from it — which is what
lets 50 goroutines share one `db` value.

### `db` vs `tx`

```go
tx, err := db.Begin()   // BEGIN — checks a connection out of the pool

tx.QueryRow(...)        // inside the transaction
db.QueryRow(...)        // NOT inside — separate connection, commits on its own

err = tx.Commit()       // COMMIT
```

Same method names, different receiver, **both compile**. This is a real bug the
compiler won't catch.

**Rule: once `Begin` has been called, `db` must not appear again until after
`Commit`.**

### `QueryRow` vs `Exec`

```go
// want a value back
var id int64
err = tx.QueryRow(sql, args...).Scan(&id)

// want nothing back
_, err = tx.Exec(sql, args...)
```

`.Scan(&id)` copies a returned column into the variable. `&id` passes the
address so `Scan` can write into it — exactly C's `scanf("%d", &x)`.

Multiple columns scan in the order the query lists them:

```go
).Scan(&id, &createdAt)   // matches RETURNING id, created_at
```

### Placeholders

```go
tx.QueryRow(theSQL, key, amount, currency)
//                   ↑     ↑        ↑
//                  $1    $2       $3
```

`$1` means **the 1st argument after the query string** — position only, not name.
Swap the argument order and you write wrong values into each column with no
error. Postgres uses `$`; other databases use `?`.

Never build SQL by concatenating strings: the driver sends values separately from
the SQL text, so a value can never be parsed as code (SQL injection), and
Postgres can reuse the query plan.

A value that varies per call gets a placeholder; a constant can be a literal
(`'succeeded'`).

---

## 12. JSON

**Serialising** = converting an in-memory value into bytes that can leave the
process. A struct is a memory layout meaningful only to this running binary; a
socket and a `TEXT` column both take bytes. JSON is the format, because that's
what HTTP clients parse.

```go
b, err := json.Marshal(body)
if err != nil {
	return 0, err
}
bodyJSON := string(b)
```

**Returns `[]byte`, not `string`** — serialisation produces bytes by definition,
and most destinations want bytes anyway (`w.Write(b)` for an HTTP response).
`string(b)` and `[]byte(s)` convert freely both ways; the difference is that
strings are immutable.

**Why it returns an error at all:** `Marshal` accepts any value, and some can't
be represented — channels, functions, cyclic pointers, NaN floats. A plain
struct of ints and strings will never fail. Check it anyway.

### Only exported fields are serialised

`encoding/json` uses reflection to walk the struct's fields, and it is another
package, so §2's rule applies unchanged: it cannot see lowercase fields.

**A struct with all-lowercase fields marshals to `{}` with a nil error.** No
warning, no failure. This is the single most likely JSON bug to lose an hour to.

Note the asymmetry in the ledger's `transferResponse`: the *type* is unexported
(nothing outside `package ledger` names it) while its *fields* are exported
(`encoding/json` must read them). That looks inconsistent and is correct.

### Key order is declaration order

Fields serialise in the order they're declared in the struct — not the order you
listed them in a composite literal. Deterministic, which is what a byte-identical
replay guarantee needs.

### `time.Time`

`time.Time` is a struct with unexported fields, so by the rule above it should
marshal to `{}`. It doesn't:

```
"created_at":"2026-08-02T17:11:54.084418+08:00"
```

Because `time.Time` implements a `MarshalJSON` method, and `encoding/json`
checks for that method first and defers to it. The format is RFC 3339, which is
what every HTTP API uses.

Worth knowing the mechanism rather than assuming JSON understands timestamps —
any type can implement `MarshalJSON` and control its own encoding.

The offset (`+08:00`) comes from the driver rendering a `TIMESTAMPTZ` into the
session's timezone. `...09:11:54Z` would be the same instant with different
bytes — and since the stored bytes are what every retry returns, the stored form
is the authority.

---

## 13. Quotes — three kinds

```go
"hello"     // string
'h'         // rune — ONE character, like C's char. Cannot hold a string.
`hello`     // raw string, spans multiple lines, no escaping needed
```

**Use backticks for SQL** — it spans lines and contains `'` freely. Also for
struct tags (§4).

And inside the SQL, Postgres's own rules differ:

- `'succeeded'` — single quotes = a **string value** ✓
- `"succeeded"` — double quotes = an **identifier** (column/table name) ✗

Also: `''` is the empty string, `' '` is a string containing a space. Never
interchangeable, in Go or SQL.

---

## 14. Tooling

```bash
cd ~/projects/ledger          # always from the module root, where go.mod lives

gofmt -w .                    # format everything (needs a path — bare -w reads stdin)
go build ./...                # compile all packages; silence = success
go run ./cmd/ledger           # build and run
go get <module>               # add a dependency
go mod tidy                   # sync go.mod and go.sum with actual imports
```

**`./...` is three dots** — "this directory and everything below." `./..` is the
parent directory and will not do what you want.

`gofmt` is not optional in Go culture — there's one canonical format and every
project expects it. It fixes spacing and alignment, but **not naming**:
`created_at` stays `created_at` until you rename it yourself.

---

## 15. The function as it stands

```go
package ledger

import (
	"database/sql"
	"encoding/json"
	"time"
)

// Entry is one movement: one account, one signed amount.
type Entry struct {
	AccountID int64
	Amount    int64
}

// transferResponse is the body returned to the caller and stored for replay.
type transferResponse struct {
	ID        int64     `json:"id"`
	Currency  string    `json:"currency"`
	Amount    int64     `json:"amount"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

func InsertTransfer(db *sql.DB, idempotencyKey string, currency string, amount int64, entries []Entry) (int64, error) {
	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	var id int64
	var createdAt time.Time
	err = tx.QueryRow(`
		INSERT INTO transfers (idempotency_key, currency, amount, status, response_body)
		VALUES ($1, $2, $3, 'succeeded', '')
		RETURNING id, created_at`,
		idempotencyKey, currency, amount,
	).Scan(&id, &createdAt)
	if err != nil {
		return 0, err
	}

	body := transferResponse{
		ID:        id,
		Status:    "succeeded",
		Amount:    amount,
		Currency:  currency,
		CreatedAt: createdAt,
	}

	b, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	bodyJSON := string(b)

	for _, entry := range entries {
		_, err = tx.Exec(`
			INSERT INTO entries (transfer_id, account_id, amount, currency)
			VALUES ($1, $2, $3, $4)`,
			id, entry.AccountID, entry.Amount, currency,
		)
		if err != nil {
			return 0, err
		}
	}

	_, err = tx.Exec(`
		UPDATE transfers SET response_body = $1 WHERE id = $2`,
		bodyJSON, id,
	)
	if err != nil {
		return 0, err
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return id, nil
}
```

Notes:

- `status` is not a parameter — the function decides it. It appears twice
  (SQL literal and struct field); when `failed` becomes reachable that
  duplication becomes a variable.
- Every entry row uses the same `id` from `RETURNING`, which is what makes them
  one transfer.
- The `''` placeholder is overwritten before `Commit`, so no committed row ever
  has an empty response body. See decision 0002.
- Still missing (Step 3): nothing handles a duplicate idempotency key. A second
  call with the same key currently returns SQLSTATE 23505 to the caller instead
  of replaying the stored body.

---

## Naming conventions

- **camelCase**, not snake_case. `idempotencyKey`, not `idempotency_key`.
  Underscores read as foreign in Go.
- `err` and `tx` are near-universal names — using anything else looks odd.
- Short names for short scopes (`e`, `i`, `tx`); longer names for wider ones.
- Acronyms stay capitalised **whole**: `ID` not `Id`, `AccountID` not
  `AccountId`, `URL` not `Url`, `HTTPServer` not `HttpServer`.