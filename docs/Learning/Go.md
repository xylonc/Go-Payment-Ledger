# Go — Learning Notes

Language reference, written for someone coming from Python and C.
Domain concepts live in `Notes.md`.

---

## 1. Project layout

```
~/projects/ledger/
  go.mod                          module github.com/xylonc/Go-Payment-Ledger
  go.sum                          checksums for every dependency
  cmd/ledger/main.go              package main   — the program that runs
  internal/ledger/store.go        package ledger — the actual work
  internal/ledger/store_test.go   package ledger — the tests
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

(There is exactly one more exception, for test files. See §18.)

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

**This rule has no exceptions, including for the standard library.** See §15 —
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
`testing`, `time`, `sync`, `encoding/json`.

Anything starting with a hostname is fetched from the internet and recorded in
`go.mod`.

Roughly Python's `import json` vs `pip install requests` — except Go puts the
download URL directly in the import line instead of using a package index.

Read the stdlib source: `ls $(go env GOROOT)/src/database/sql/`. It's ordinary
Go and unusually readable.

**Go refuses to compile an unused import.** Not a warning — an error:

```
internal/ledger/store.go:10:2: "github.com/jackc/pgx/v5/pgconn" imported and not used
```

Delete a block of code that was the only user of an import and the build breaks
until the import goes too. Mildly annoying during experiments; it does mean a Go
file's imports are never a lie about what it uses.

### Blank imports — importing for side effects

```go
import (
	"database/sql"
	_ "github.com/jackc/pgx/v5/stdlib"
)
```

That underscore is the **blank identifier** again (§6). It says: *I know I never
type `stdlib.` anywhere, import it anyway.*

Why you'd want that: `database/sql` contains no Postgres code (§14). A driver
package registers itself with `database/sql` when its initialisation code runs,
and importing it is what makes that happen. You want the registration, not the
name.

Without the blank import, `sql.Open("pgx", ...)` compiles fine and fails at
runtime with an unknown-driver error. Knowing this pattern is the difference
between a five-second fix and an hour.

**Test files need their own copy of it.** `store.go` imports only
`database/sql`; the driver registration lives in `main.go`, which a test never
touches. So `store_test.go` carries the blank import too.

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

### Zero values

Declaring without assigning gives the **zero value**, and Go guarantees it:

| type | zero |
|---|---|
| numbers | `0` |
| string | `""` |
| pointer, slice, map, interface | `nil` |
| struct | every field zeroed, recursively |

Not "undefined" as in C. It is always a specific, defined value.

This is why `var wg sync.WaitGroup` needs no initialisation (§17) — a
`WaitGroup` whose fields are all zero *is* an empty waitgroup. Types are often
designed so their zero value is the useful starting state.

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

**Backticks, not quotes** — a raw string (§16), so backslashes aren't escapes.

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
matters in practice — except in §17, where it matters a lot.)

```go
len(entries)     // 2
entries[0]       // zero-indexed like C
```

### `make` — a slice of a known size

```go
bodies := make([]string, 50)
```

Creates a slice of length 50, every element already at its zero value (`""`).
Roughly `calloc`.

Different from `[]string{}`, which has length **zero** — `bodies[0]` on that
panics with an index-out-of-range. `make` is the built-in for slices, maps and
channels when you want a size up front.

The reason it matters here: fifty goroutines can each write to their own index of
a `make`d slice with no locking at all. Reasoning in §17.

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

### The loop variable is per-iteration (Go 1.22+)

```go
for i := 0; i < 50; i++ {
	go func() {
		fmt.Println(i)   // fine on 1.22+
	}()
}
```

Before Go 1.22 all fifty goroutines shared **one** `i`, and each printed whatever
it happened to hold when it ran — usually 50. The standard workaround was to pass
it in as a parameter, which is why most tutorials online still show that.

This module is on `go 1.25.0`, so each iteration gets its own `i` and the naive
version is correct. Worth knowing the history because the old advice is still
everywhere.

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

### `const`

```go
const n = 50
```

A compile-time constant — the value is baked into the machine code and there is
no variable at runtime. `var n = 50` would behave identically wherever nothing
reassigns it; `const` states the intent and makes reassignment a compile error.

---

## 8. Functions and multiple returns

```go
func InsertTransfer(db *sql.DB, key string, currency string, amount int64, entries []Entry) (string, error)
```

- `func` is the keyword (Python's `def`).
- Parameters are `name type` — reversed from C.
- Return types go in parens after the parameters.
- **Multiple return values** are native, no tuple needed.

`*sql.DB` is a pointer, same `*` as C. `&x` takes an address, same as C.

### The error convention is strict

For anything fallible the last return is an `error`, and **on failure every other
return value is its zero value.** Callers depend on this.

```go
return "", fmt.Errorf("begin transaction: %w", err)   // yes
return "could not begin", err                          // no
```

The second version puts an English sentence in the slot reserved for the HTTP
response body. If a caller ever ignored the error, a client would receive
`could not begin` as their transfer receipt. Context about what went wrong
belongs *in the error*, not beside it.

### Everything is passed by value

**Every argument in Go is copied.** No exceptions, no reference parameters. If a
function needs to modify the caller's variable, the caller passes its address and
the function writes through the pointer — exactly C.

This is why `Scan(&id)` and `errors.As(err, &pgErr)` take addresses (§11, §14).

---

## 9. Errors are values

**Go has no exceptions. Nothing is thrown.** A function that can fail returns its
failure alongside its result, and the caller checks it by hand:

```go
tx, err := db.Begin()
if err != nil {
	return "", err
}
```

- **`nil`** = "nothing here", Go's null.
- **`err != nil`** = something went wrong.
- `return "", err` — a zero value plus the error; the caller decides.
- `return bodyJSON, nil` — success. `nil` in the error slot means "no error."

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
`no new variables on left side of :=`. It also stops a short-lived `err` from
shadowing an outer one, a real source of confusion in long functions.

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

### Two kinds of check, and they are not the same thing

In test code especially, it's worth naming which is which:

```go
if err := db.QueryRow(...).Scan(&transferCount); err != nil {
	t.Fatalf("count transfers: %v", err)     // ← plumbing: did the query run?
}
if transferCount != 1 {
	t.Fatalf("got %d, want 1", transferCount) // ← assertion: is the answer right?
}
```

The first fails when the *test* is broken — bad SQL, dead database, wrong column
type. The second fails when the *system under test* is broken. Only the second
one is testing anything.

Every database call gets a plumbing check; only some get an assertion after it.

---

## 10. Interfaces

An interface is a contract: a list of method signatures. Any type with those
methods satisfies it.

`error` is the smallest useful one, and it is defined in the language as:

```go
type error interface {
    Error() string
}
```

One method. That is the entire contract.

### Satisfaction is structural

There is no `implements` keyword and no inheritance. `*pgconn.PgError` and
`*net.OpError` are unrelated types that have never heard of each other. Each
defines a method called `Error() string`, and that alone makes both of them
usable as an `error`. Nobody declares the relationship; the compiler checks the
shape.

This is unlike Java or C++, where a class must name the interface it implements,
or inherit from a base class.

### `Error()` is a method, not a field

Easy to misread. `err` does not *hold* a string. `Error()` is a function that
builds one when called:

```go
func (e *PgError) Error() string {
    return e.Severity + ": " + e.Message
}
```

The struct underneath holds `Severity`, `Code`, `Message`, `Detail` as separate
fields. `Error()` is one lossy *view* of that data — it glues two fields
together and discards the rest. Which is exactly why the `Code` field is
reachable even though it never appears in the message.

### Concrete type vs interface type

```go
var p *pgconn.PgError = something   // concrete — the compiler knows the layout
var e error = p                     // interface — the compiler knows only Error()
```

Go is **statically typed**: every variable's type is fixed at compile time and
usage is checked before the program runs. So `e.Code` does not compile. The
field exists in memory; the compiler refuses to reach it, because as far as it
knows `e` might contain something with no `Code` field at all.

Same situation as a `void *` in C. The bytes are there; you cannot dereference a
member until you tell the compiler what the type really is.

### An interface value is two words

This is the mechanism behind everything above.

```
e  →  ┌──────────────────────┐
      │ type:  *PgError      │   which type is actually in here
      │ data:  0x7f3a20      │   where the struct lives
      └──────────────────────┘
```

The `data` half is the `void *`. The `type` half is what C throws away and Go
keeps.

In C you would hand-build this:

```c
struct error_iface {
    char *(*error_fn)(void *self);   /* which implementation to call */
    void  *data;                     /* the struct itself */
};
```

A function pointer plus a data pointer. Callers do `e.error_fn(e.data)` without
knowing which kind they hold.

### Why the tag has to exist

Two types both define `Error()`, with different bodies. At:

```go
var err error = whatever()
fmt.Println(err.Error())
```

the compiler cannot know which body to jump to — `whatever()` might return
either, decided at runtime. So the address of the right function travels *with
the value*. That is **dynamic dispatch**, the same thing `virtual` gives you in
C++. Go has the dispatch without the class hierarchy.

Concrete types need none of this: `var p *pgconn.PgError` has exactly one
possible `Error()`, and the compiler hardcodes the jump.

`errors.As` is a second, opportunistic use of information that had to be there
anyway.

---

## 11. `errors.As` and `errors.Is`

Two ways to ask what an error really is. They answer different questions.

### `errors.As` — is it this *type*?

```go
var pgErr *pgconn.PgError
if errors.As(err, &pgErr) && pgErr.Code == "23505" {
    // duplicate key
}
```

Line by line:

1. Declare a nil pointer of the type you are hoping for. Its *type* is the
   question being asked; its contents are irrelevant.
2. Pass its **address**. `errors.As` compares `*pgconn.PgError` against the type
   half of `err`.
3. Match → it copies the data pointer into `pgErr` and returns `true`. Now the
   compiler knows the layout and `pgErr.Code` compiles.
4. No match → it calls `err.Unwrap()` to get the error underneath and repeats.
5. Out of layers → `false`, `pgErr` stays nil.

Use it when the error carries **fields you need to read**.

### `errors.Is` — is it this *value*?

```go
if errors.Is(err, sql.ErrNoRows) {
	// the query matched nothing
}
```

`sql.ErrNoRows` is a **sentinel**: one specific error value the standard library
declares once and returns whenever a `QueryRow` finds no row. There are no fields
to extract. The only question is "is this that error," so comparison is by value.

Like `As`, it unwraps `%w` layers rather than looking only at the top.

| | question | example |
|---|---|---|
| `errors.As` | is it this type — give me the struct | `*pgconn.PgError`, then read `.Code` |
| `errors.Is` | is it this exact value | `sql.ErrNoRows` |

### Why `&pgErr` and not `pgErr`

**Every argument in Go is copied** (§8). Passing `pgErr` hands over a copy of the
nil; assigning to that copy changes nothing back home. `errors.As` needs to
*write* to your variable, so it needs the variable's address.

Identical to an out-parameter in C:

```c
void find(err_t err, PgError **out) { *out = ...; }

PgError *pgErr = NULL;
find(err, &pgErr);
```

Note what points where: you pass the address *of the variable*; what ends up
*in* the variable is the address of the struct.

`errors.Is` needs no address — it only reads.

### Why not a plain type assertion

```go
pgErr, ok := err.(*pgconn.PgError)   // works, but brittle
```

This only looks at the outermost error. Errors get wrapped in layers by
`fmt.Errorf("...: %w", err)`, and a type assertion sees the wrapper, not what is
buried inside it. `errors.As` unwraps. Use it by default.

### Why not match on the message

`Error()` returns something like
`duplicate key value violates unique constraint "transfers_idempotency_key_key"`.
Searching that string for "duplicate" works until the server runs in a different
locale or a Postgres release rewords it — and then idempotency silently stops
working. `Code` is stable and documented. Match on the code, never the prose.

### Short-circuit matters

```go
if errors.As(err, &pgErr) && pgErr.Code == "23505" {
```

If `As` returns false, Go never evaluates the right-hand side, so `pgErr` is
never dereferenced while nil. Writing the two conditions in the other order
would panic.

---

## 12. Wrapping errors with `%w`

`fmt.Errorf` builds an error with a formatted message. The `%w` verb *wraps*:
the new error carries your text and keeps the original reachable underneath.

```go
return "", fmt.Errorf("insert entry for account %d: %w", entry.AccountID, err)
```

A caller that adds its own layer ends up with a readable chain:

```
create transfer: insert entry for account 2: ERROR: insert or update on table ...
```

Conventions:

- lowercase, no trailing punctuation
- no `"failed to"` or `"Error:"` prefix — each layer adds one, and they stack
  into noise
- name the *operation*, so the chain reads as a path
- include identifying values (`%d` for an id, `%q` for a string, which quotes it
  so an empty or whitespace value is visible rather than invisible)

`%w` vs `%v`: `%v` flattens the original to text and the structure is gone
forever. `%w` keeps it, which is what lets `errors.As` and `errors.Is` still
find a `*PgError` several layers up.

`%v` is still the right verb when you are *printing* rather than returning —
`t.Fatalf("count transfers: %v", err)` in a test has no caller to unwrap
anything.

---

## 13. `defer`

Schedules a call to run **when the function returns — by any path**: early
return, normal return, or panic. Python's `finally` without needing a block.

```go
tx, err := db.Begin()
if err != nil {
	return "", err       // no tx exists — nothing to roll back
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

Same reasoning applies to `defer wg.Done()` as the first line of a goroutine
(§17): the guarantee you want is "on every exit path, including a panic," and
`defer` is how you get it without auditing every `return`.

---

## 14. `database/sql`

Standard library, and it contains **no Postgres**. It's an interface — `sql.DB`,
`sql.Tx`, `QueryRow`, `Exec` — defined in terms of a driver supplied separately.
Go ships the shape; you plug in the database (registered via a blank import, §3).

So `store.go` needs only `database/sql`. The driver is imported once in
`main.go` — and once more in `store_test.go`, which never touches `main.go`.

### `sql.Open` does not open anything

The name is a historical accident. `sql.Open` validates the driver name, parses
the connection string, and returns a `*sql.DB`. **No socket is opened. No server
is contacted.** With Postgres switched off entirely, that call still succeeds.

`*sql.DB` is **not a connection — it's a pool.** It creates connections lazily,
hands them out when a query needs one, takes them back afterwards, and reuses
them.

The sequence, precisely:

```
Open   → pool exists, 0 connections
Ping   → pool dials 1, uses it, returns it to the pool
Begin  → borrows one (reuses an idle one, or dials another)
Commit → gives it back
```

So `Open` is not lazy initialisation of a single connection — it never opens one
at all. `Ping` is what forces the first real one:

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

`Ping` turns "misconfigured" from a mystery failure three functions deep into a
clear error on line one.

(That connection string uses the unix socket, which is what makes peer auth work
— the same mechanism as a bare `psql ledger`. No password because there isn't
one; the OS vouches for you.)

### One pool, many callers

`*sql.DB` is **safe for concurrent use**. Fifty goroutines calling `db.Begin()`
on one pool is the intended usage: internal locking, a different connection each,
more dialled as demand arrives.

Calling `sql.Open` fifty times would not crash — it would create **fifty
independent pools**, each dialling its own connections, none of them sharing
anything. Not a concurrency bug; a design one. The pool's entire purpose is
reuse.

**`sql.Open` is a constructor: once, at startup. `db.Begin` is the working call:
per request.** Which is why functions take `db *sql.DB` as a parameter instead of
opening their own — the pool is the thing being shared.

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
`Commit`.** The one deliberate exception is the replay path, which rolls back
*first* and then queries on `db` — see `Notes.md` §5.

### `QueryRow` vs `Exec` vs `Query`

```go
// want one row back
var id int64
err = tx.QueryRow(sql, args...).Scan(&id)

// want nothing back
_, err = tx.Exec(sql, args...)

// want many rows
rows, err := tx.Query(sql, args...)
```

`.Scan(&id)` copies a returned column into the variable. `&id` passes the
address so `Scan` can write into it — exactly C's `scanf("%d", &x)`.

Multiple columns scan in the order the query lists them:

```go
).Scan(&id, &createdAt)   // matches RETURNING id, created_at
```

### `QueryRow` silently discards extra rows

Worth its own heading because it's a trap.

`QueryRow` selects **at most one row**. If the query returns several, `Scan`
reads the **first and throws the rest away**. No error, no warning. The only
error it reports about row count is `sql.ErrNoRows`, for zero rows.

So one row and five rows are indistinguishable to the caller.

Consequence for tests: you cannot use `QueryRow` to check *how many* rows exist.
`SELECT COUNT(*)` is the answer to that question — it always returns exactly one
row containing a number, even when the count is zero.

```go
// asks "how many?" — correct
db.QueryRow(`SELECT COUNT(*) FROM transfers WHERE idempotency_key = $1`, key)

// asks "which one?" — only safe once you know there is exactly one
db.QueryRow(`SELECT id FROM transfers WHERE idempotency_key = $1`, key)
```

In `store_test.go` the count assertion runs first *and* `Fatalf`s on failure,
which is what makes the second query safe. That ordering is deliberate, not
stylistic — and it was load-bearing on 5 August, when the constraint-dropped
experiment produced fifty rows for one key. The `Fatalf` stopped the test before
the `SELECT id` could return an arbitrary one of them. `Notes.md` §10.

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

## 15. JSON

**Serialising** = converting an in-memory value into bytes that can leave the
process. A struct is a memory layout meaningful only to this running binary; a
socket and a `TEXT` column both take bytes. JSON is the format, because that's
what HTTP clients parse.

```go
b, err := json.Marshal(body)
if err != nil {
	return "", fmt.Errorf("marshal transfer response: %w", err)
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
"created_at":"2026-08-04T22:01:51.231303+08:00"
```

Because `time.Time` implements a `MarshalJSON` method, and `encoding/json`
checks for that method first and defers to it. The format is RFC 3339, which is
what every HTTP API uses.

Worth knowing the mechanism rather than assuming JSON understands timestamps —
any type can implement `MarshalJSON` and control its own encoding.

The offset (`+08:00`) comes from the driver rendering a `TIMESTAMPTZ` into the
session's timezone. `...14:01:51Z` would be the same instant with different
bytes — and since the stored bytes are what every retry returns, the stored form
is the authority.

---

## 16. Quotes — three kinds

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

## 17. Concurrency — goroutines and `WaitGroup`

### `go` starts something and moves on

```go
go doSomething()
```

The function begins running **concurrently** and the next line executes without
waiting for it.

**Is a goroutine a thread?** Yes, in the general sense — but not an *OS* thread,
and the distinction is the whole reason fifty is free.

| | OS thread (`pthread_create`) | goroutine |
|---|---|---|
| known to | the kernel | the Go runtime only |
| created by | a syscall | allocating a struct |
| stack | fixed at creation, often 8MB | **2KB, grows as needed** |
| switching | into the kernel and back | a few register moves in userspace |

Go's runtime keeps a small pool of real OS threads — `GOMAXPROCS` of them, your
CPU count by default — and multiplexes goroutines onto them. **M goroutines on N
OS threads**, called M:N scheduling. Other languages call the small unit a green
thread or a fibre.

When a goroutine blocks — on a channel, a lock, or a database round trip — the
runtime parks it and runs a different one on that same OS thread. The thread
never idles.

The growable stack is what makes the arithmetic work. A pthread's stack size is
fixed when you create it, so 1000 threads at 8MB reserve 8GB of address space
before running a line. A goroutine starts at 2KB and the runtime reallocates and
copies when it needs more — only possible because the runtime knows which words
in the stack are pointers, which the kernel does not.

Fifty goroutines is roughly 100KB. Fifty pthreads is a decision.

### `sync.WaitGroup`

A counter with a blocking wait. Three methods, and that is the whole API:

```go
var wg sync.WaitGroup

wg.Add(1)    // counter +1
wg.Done()    // counter -1
wg.Wait()    // block until the counter reaches 0
```

`var wg sync.WaitGroup` needs no initialisation — the zero value (§4) is a usable
empty waitgroup.

You need it because if the enclosing function returns, the program moves on and
unfinished goroutines are killed mid-flight, silently.

### The shape

```go
const n = 50
var wg sync.WaitGroup

for i := 0; i < n; i++ {
	wg.Add(1)
	go func() {
		defer wg.Done()
		// work
	}()
}

wg.Wait()
```

Three placements, all load-bearing:

```
Add(1)   in the loop, BEFORE go
Done()   deferred, FIRST line inside
Wait()   after the loop
```

**Why `Add` must be outside.** Put it inside the goroutine and it is a race. `go`
returns immediately, so fifty iterations of "launch and move on" take
microseconds and the main goroutine reaches `Wait()`. If the scheduler has not
run *any* of them yet, the counter is still **0** — `Wait` returns instantly, the
function returns, and fifty goroutines die mid-work.

The test passes. In milliseconds. Having tested nothing.

It isn't "the counter might reach 30 instead of 50." It's that there is no
guarantee `Add` ran *at all* before `Wait`. In the loop it runs in the main
goroutine, sequentially, before `Wait` is ever reached.

(Same failure family as check-then-insert: two operations that must be ordered,
with nothing enforcing the order.)

**Why `Done` is deferred.** It must run on every exit path including a panic.
Miss one and `Wait` blocks forever — no error, no output, just a test sitting
there until Go's ten-minute timeout kills it.

### Anonymous functions and closures

```go
func() {
	// body
}()
```

A function with no name, defined and called in place — the trailing `()` is the
call. `go` applies to that call.

The body uses `db`, `key`, `entries`, `i`, none of which are parameters. An
anonymous function **captures** variables from the enclosing scope; that is a
closure, and it's why this shape is idiomatic for goroutines. A named function
would need all four passed explicitly.

Capture is **by reference**. All fifty goroutines share the same `key` variable —
which is exactly right here, since they are supposed to send an identical string.
It's also what bites people when the captured variable *changes* underneath the
goroutine. Nothing mutates after launch here.

### Writing results back without a lock

Fifty goroutines each produce a string. The instinct is to append to a shared
slice:

```go
bodies = append(bodies, body)   // ✗ data race
```

`append` reads the slice header, possibly reallocates the backing array, and
writes the header back. Two goroutines doing that at once corrupt it.

The fix needs no lock at all:

```go
bodies := make([]string, n)     // full length up front

// inside goroutine i:
bodies[i] = body
```

Preallocate, and give each goroutine its own index. The backing array never
moves, because nothing appends and the length never changes. `bodies[3]` and
`bodies[17]` are different memory addresses — no more contention than two threads
writing different elements of a C array.

### The race detector

```bash
go test ./internal/ledger -race
```

`-race` instruments every memory access and reports two goroutines touching the
same address when at least one is a write. Costs 5–10x runtime (0.11s → 1.10s on
this project's test) and is the single best tool Go gives you here.

It is **not** a static check — it only sees races that actually occur during that
run. A clean `-race` is strong evidence, not proof. Run it anyway, every time.

---

## 18. Testing

### The three rules

**1. The filename ends in `_test.go`.** Not a convention — `go build` excludes
those files entirely, so test code never ships in the binary.

**2. The package line.** This is the one exception to "one folder, one package":

```go
package ledger        // same package — can see unexported names
package ledger_test   // external — only the exported API
```

`ledger_test` is stricter: it forces you to test only what a real caller can
reach. `store_test.go` uses `package ledger` because it needs no distance and
the simpler option costs nothing here. It means `InsertTransfer` and `Entry` are
callable without a package prefix.

**3. The function signature is fixed:**

```go
func TestConcurrentIdempotency(t *testing.T) {
}
```

Must start with `Test`, take `*testing.T`, return nothing. `go test` finds
functions by that shape.

### Failing

```go
t.Errorf("got %d entries for transfer %d, want 2", entryCount, transferID)
t.Fatalf("got %d transfer rows for key %q, want 1", transferCount, key)
```

- **`Errorf`** — record the failure, **keep going**
- **`Fatalf`** — record it and **stop this test immediately**

Both format like `Printf`.

Choose `Fatalf` when continuing is pointless or misleading: the database won't
open, or a count assertion failed in a way that makes every later assertion
meaningless. Choose `Errorf` when you'd rather see all the failures at once —
one broken run reporting three independent problems is more useful than three
runs reporting one each.

`*testing.T` is safe to call from multiple goroutines. One of the few standard
library types that documents this explicitly, which is what makes `t.Errorf`
inside a goroutine legal.

**A consequence to expect:** a `Fatalf` on the first assertion means you see one
failure, not three. On 5 August `transferCount = 50` fired and the entry count
never ran; the 100-entry figure had to come from psql afterwards. That is the
design working, not a gap — the assertions below it were unsafe once the first
one was false.

### Running

```bash
go test ./internal/ledger        # one package
go test ./internal/ledger -v     # verbose: each test name and t.Log output
go test ./... -race              # everything, with the race detector
go test ./... -race -count=1     # ... and bypass the result cache (§19)
```

Silence means pass.

### Make it fail on purpose

A test that has never failed is a test being trusted on faith. Break something
deliberately, watch the test go red, then revert.

Done twice, and the two runs demonstrate opposite things — written up in
`Notes.md` §10:

| | broken | result |
|---|---|---|
| 4 Aug | the Go code | data stayed correct, 48 callers got errors |
| 5 Aug | the `UNIQUE` constraint | 50 duplicate transfers, zero errors |

Four things worth carrying from them:

- **Predict the failure before running it.** A wrong prediction is information.
  The 4 August prediction was wrong and taught more than the passing run did.
- **An assertion that cannot fail is not an assertion.** With the `UNIQUE`
  constraint in place, `transferCount != 1` can never fire no matter how broken
  the Go code is. Seeing it fire required dropping the constraint.
- **Change one variable per experiment.** Breaking the code *and* the schema
  together gives a red test you can't attribute to either.
- **Check the test actually ran.** See §19 — the first attempt at the 5 August
  experiment returned a cached pass.

---

## 19. Tooling

```bash
cd ~/projects/ledger          # always from the module root, where go.mod lives

gofmt -w ./...                # format everything
go build ./...                # compile all packages; silence = success
go run ./cmd/ledger           # build and run
go test ./... -race           # run every test with the race detector
go get <module>               # add a dependency
go mod tidy                   # sync go.mod and go.sum with actual imports
```

**`./...` is three dots** — "this directory and everything below." `./..` is the
parent directory and will not do what you want.

### The test result cache

Go caches test results. If the package's source files, the test binary and the
command-line flags are all unchanged since a previous successful run, `go test`
**does not run the test** — it reprints the stored result:

```
ok      github.com/xylonc/Go-Payment-Ledger/internal/ledger     (cached)
```

`(cached)` in place of a duration is the tell. It is easy to miss, because the
line still says `ok`.

**The cache reasons about source code. It cannot see the database.** Every input
this project's test actually depends on — the schema, the constraints, the rows —
is invisible to it. So:

```bash
go test ./internal/ledger -race -count=1
```

`-count=1` means "run once" rather than reusing a result, and is the idiomatic
way to force execution. **Mandatory after any change to the database.** On
5 August the constraint was dropped, nothing in Go changed, and `go test`
cheerfully reprinted the previous green result — a false pass that briefly looked
like the `ALTER TABLE` hadn't worked. `Notes.md` §10.

(`go clean -testcache` wipes the cache entirely. Heavier than needed; `-count=1`
is the per-run answer.)

### `gofmt`

- `-w` = **write**. Without it the reformatted source is printed to the terminal
  and the file is untouched.
- bare `gofmt -w` with no path reads stdin and appears to hang.
- run it from the module root or it only sees part of the tree.

It is not optional in Go culture — there's one canonical format and every project
expects it. It fixes spacing, alignment and indentation, but **not naming**:
`created_at` stays `created_at` until you rename it yourself.

Import *grouping* is convention rather than something `gofmt` enforces: stdlib
first, blank line, then third-party. `gofmt` sorts alphabetically *within* a
group but will not insert the blank line.

```go
import (
	"database/sql"
	"log"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/xylonc/Go-Payment-Ledger/internal/ledger"
)
```

### psql, since it is half the toolchain here

Two parsers share one prompt, and they have different rules.

**Backslash commands (`\d`, `\q`, `\set`) are psql's own**, not SQL. psql splits
the line on whitespace itself and **does not understand `--` comments**. So this:

```
\d transfers    -- confirm the constraint name
ALTER TABLE transfers DROP CONSTRAINT transfers_idempotency_key_key;
```

produces a stream of `\d: extra argument "..." ignored` and the `ALTER` never
reaches the server at all. The rule: **a backslash command gets its own line,
with nothing after it.** SQL statements can carry `--` comments freely, because
those go to Postgres, which does understand them.

Useful ones:

```
\d transfers        describe a table — columns, indexes, constraints
\dt                 list tables
\set VERBOSITY verbose    show SQLSTATE codes on errors
\q                  quit
```

---

## 20. The function as it stands

```go
package ledger

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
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

func InsertTransfer(db *sql.DB, idempotencyKey string, currency string, amount int64, entries []Entry) (string, error) {
	tx, err := db.Begin()
	if err != nil {
		return "", fmt.Errorf("begin transaction: %w", err)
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

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		tx.Rollback()

		var response string
		if err := db.QueryRow(`
			SELECT response_body FROM transfers WHERE idempotency_key = $1`,
			idempotencyKey,
		).Scan(&response); err != nil {
			return "", fmt.Errorf("replay stored response for key %q: %w", idempotencyKey, err)
		}
		return response, nil
	}
	if err != nil {
		return "", fmt.Errorf("insert transfer row: %w", err)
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
		return "", fmt.Errorf("marshal transfer response: %w", err)
	}
	bodyJSON := string(b)

	for _, entry := range entries {
		if _, err := tx.Exec(`
			INSERT INTO entries (transfer_id, account_id, amount, currency)
			VALUES ($1, $2, $3, $4)`,
			id, entry.AccountID, entry.Amount, currency,
		); err != nil {
			return "", fmt.Errorf("insert entry for account %d: %w", entry.AccountID, err)
		}
	}

	if _, err := tx.Exec(`
		UPDATE transfers SET response_body = $1 WHERE id = $2`,
		bodyJSON, id,
	); err != nil {
		return "", fmt.Errorf("store response body for transfer %d: %w", id, err)
	}

	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("commit transfer %d: %w", id, err)
	}

	return bodyJSON, nil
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
- The `23505` branch calls `tx.Rollback()` explicitly *before* querying on `db`,
  even though a deferred `Rollback` already exists. Both reasons are in
  `Notes.md` §5: the transaction is poisoned, and holding it would leak a pool
  connection while asking for a second one.
- The signature returns the body rather than the id, so first-write and replay
  are indistinguishable to the caller. Decision 0003.
- **Nothing in this function enforces idempotency.** Measured on 5 August: with
  the `UNIQUE` constraint dropped and this code unchanged, fifty concurrent calls
  produced fifty transfers and no errors. The `23505` branch handles a rejection;
  it cannot produce one.

### Bugs hit while writing it

Worth keeping, because each has a general lesson:

| bug | lesson |
|---|---|
| `errors.As(err, pgErr)` | out-parameters need the **address** (§11) |
| `SELECT ... RETURNING` | `RETURNING` belongs to `INSERT`/`UPDATE`/`DELETE`, not `SELECT` |
| re-querying on `tx` after failure | a failed transaction returns `25P02` for everything until rollback |
| `return "could not begin", err` | on failure, every non-error return is its **zero value** (§8) |

---

## 21. Naming conventions

- **camelCase**, not snake_case. `idempotencyKey`, not `idempotency_key`.
  Underscores read as foreign in Go.
- `err`, `tx`, `wg`, `db` are near-universal names — using anything else looks
  odd.
- Short names for short scopes (`e`, `i`, `tx`); longer names for wider ones.
- Acronyms stay capitalised **whole**: `ID` not `Id`, `AccountID` not
  `AccountId`, `URL` not `Url`, `HTTPServer` not `HttpServer`.
- Test functions describe the property, not the function under test:
  `TestConcurrentIdempotency`, not `TestInsertTransfer2`.