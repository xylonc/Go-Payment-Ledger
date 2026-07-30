# Go — Learning Notes

Language reference, written for someone coming from Python and C.
Domain concepts live in `ledger-concepts.md`.

---

## 1. Project layout

```
~/projects/ledger/
  go.mod                     module github.com/xylonc/Go-Payment-Ledger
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

The import path is the folder path from the module root.

### Exported vs unexported

**Capitalisation is the access modifier.** There is no `public` keyword.

```go
func InsertTransfer(...)   // visible to other packages
func insertTransfer(...)   // visible only within this package
```

Applies to struct fields too — `AccountID` is exported, `accountID` is not.

---

## 3. Imports

```go
import (
	"database/sql"                    // stdlib — no domain
	"github.com/jackc/pgx/v5/stdlib"  // third party — has a domain
)
```

**No dots, no hostname → standard library**, shipped with Go, nothing to
download, nothing in `go.mod`. `fmt`, `os`, `net/http`, `context`, `errors`,
`testing`.

Anything starting with a hostname is fetched from the internet and recorded in
`go.mod`.

Roughly Python's `import json` vs `pip install requests` — except Go puts the
download URL directly in the import line instead of using a package index.

Read the stdlib source: `ls $(go env GOROOT)/src/database/sql/`. It's ordinary
Go and unusually readable.

**Go refuses to compile an unused import.** Not a warning — an error.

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
to repeat the type name.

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
err = tx.QueryRow(...).Scan(&id)   // Scan needs somewhere to write
```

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
(`missing return`), which is what catches a function that ends on
`err = tx.Commit()` and stops.

### Idiom: scoped error check

```go
if err := tx.Commit(); err != nil {
	return 0, err
}
```

Declares `err` and tests it in one statement; the variable exists only inside the
`if`. Common when you don't need the error afterwards.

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
Go ships the shape; you plug in the database.

So `store.go` needs only `database/sql`. The driver is imported once in
`main.go`.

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

`sql.DB` is a **pool** of connections, not one connection. `Begin` checks one
out; it stays out until `Commit` or `Rollback`.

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

## 12. Quotes — three kinds

```go
"hello"     // string
'h'         // rune — ONE character, like C's char. Cannot hold a string.
`hello`     // raw string, spans multiple lines, no escaping needed
```

**Use backticks for SQL** — it spans lines and contains `'` freely.

And inside the SQL, Postgres's own rules differ:

- `'succeeded'` — single quotes = a **string value** ✓
- `"succeeded"` — double quotes = an **identifier** (column/table name) ✗

---

## 13. Tooling

```bash
cd ~/projects/ledger          # always from the module root, where go.mod lives

gofmt -w .                    # format everything (needs a path — bare -w reads stdin)
go build ./...                # compile all packages; silence = success
go run ./cmd/ledger           # build and run
go mod tidy                   # sync go.mod with actual imports
```

**`./...` is three dots** — "this directory and everything below." `./..` is the
parent directory and will not do what you want.

`gofmt` is not optional in Go culture — there's one canonical format and every
project expects it. Run it, then `git diff` to see what it changed.

---

## 14. The finished function

```go
package ledger

import (
	"database/sql"
)

// Entry is one movement: one account, one signed amount.
type Entry struct {
	AccountID int64
	Amount    int64
}

func InsertTransfer(db *sql.DB, idempotencyKey string, currency string, amount int64, entries []Entry) (int64, error) {
	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	var id int64
	err = tx.QueryRow(`
		INSERT INTO transfers (idempotency_key, currency, amount, status, response_body)
		VALUES ($1, $2, $3, 'succeeded', '')
		RETURNING id`,
		idempotencyKey, currency, amount,
	).Scan(&id)
	if err != nil {
		return 0, err
	}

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

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return id, nil
}
```

Note: `status` is not a parameter — the function decides it. And every entry row
uses the same `id` from `RETURNING`, which is what makes them one transfer.

---

## Naming conventions

- **camelCase**, not snake_case. `idempotencyKey`, not `idempotency_key`.
  Underscores read as foreign in Go.
- `err` and `tx` are near-universal names — using anything else looks odd.
- Short names for short scopes (`e`, `i`, `tx`); longer names for wider ones.
- Acronyms stay capitalised: `AccountID`, not `AccountId`. `URL`, not `Url`.