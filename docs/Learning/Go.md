# Go — Learning Notes

Language reference, written for someone coming from Python and C.
Domain concepts live in `Notes.md`.

---

## 1. Project layout

```
~/projects/ledger/
  go.mod                          module github.com/xylonc/Go-Payment-Ledger
  go.sum                          checksums for every dependency
  cmd/ledger/main.go              package main    — the program that runs
  internal/ledger/store.go        package ledger  — the database work
  internal/ledger/store_test.go   package ledger  — the tests
  internal/httpapi/server.go      package httpapi — the HTTP layer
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

### Why two packages under `internal/`

`ledger` and `httpapi` are split by **what each one is allowed to know**:

```
internal/ledger    imports database/sql and pgconn.  Speaks SQL.
internal/httpapi   imports net/http and encoding/json.  Speaks HTTP.
```

Neither imports the other's vocabulary, and the compiler is what keeps it that
way — if `ledger` ever needed `net/http`, something has gone wrong. See section 27 and
decision 0006 for what crosses the boundary instead.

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

(There is exactly one more exception, for test files. See section 18.)

**A collision worth avoiding.** A folder named `internal/http` would want
`package http`, which then clashes with the standard library's `http` in every
file importing both. Hence `internal/httpapi` — folder and package agree, and
nothing shadows the stdlib.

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

**Exporting controls who can reach *in*, never who you can reach *out* to.**
`handleCreateTransfer` is unexported and still calls `ledger.InsertTransfer`
freely. The lowercase name only stops other packages from calling *it*.

**This rule has no exceptions, including for the standard library.** See section 15 —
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
`testing`, `time`, `sync`, `strconv`, `encoding/json`.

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

That underscore is the **blank identifier** again (section 6). It says: *I know I never
type `stdlib.` anywhere, import it anyway.*

Why you'd want that: `database/sql` contains no Postgres code (section 14). A driver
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

Not a class. It holds data. Methods can be attached later (section 22), but Go has no
object system.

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
| bool | `false` |
| pointer, slice, map, interface | `nil` |
| struct | every field zeroed, recursively |

Not "undefined" as in C. It is always a specific, defined value.

This is why `var wg sync.WaitGroup` needs no initialisation (section 17) — a
`WaitGroup` whose fields are all zero *is* an empty waitgroup. Types are often
designed so their zero value is the useful starting state.

**The empty composite literal gives you one on demand.** `Transfer{}` is the
zero `Transfer`, and it's what a failing function returns in the slot where a
real one would go:

```go
return Transfer{}, false, fmt.Errorf("query transfer %d: %w", id, err)
```

Struct equivalent of `""` for a string or `0` for an int (section 8).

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

**Backticks, not quotes** — a raw string (section 16), so backslashes aren't escapes.

They exist here because two conventions collide: Go wants `CreatedAt`
(MixedCaps, exported), JSON wants `created_at`. The tag bridges them. Without
tags you'd get `{"ID":1,"CreatedAt":...}` — valid, but not idiomatic JSON.

**Nothing checks that a tag is sensible.** Cross two of them and you'll
serialise the currency under the key `status`, with no error at compile time or
runtime. Read them carefully; nothing else will.

**Only structs that get marshalled need them.** `ledger.Transfer` has no tags,
because it is scanned from database columns and `Scan` matches by *position*, not
by name — it never reads a tag. Tags on it would sit inert until something
serialised it. See section 27 for why that's a boundary and not an oversight.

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
matters in practice — except in section 17, where it matters a lot.)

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
a `make`d slice with no locking at all. Reasoning in section 17.

### Maps, and why not used for entries

```go
m := map[int64]int64{1: -500, 2: 500}
```

Python's dict. Rejected for entries because:

1. **Keys are unique** — a transfer touching the same account twice would
   silently lose a movement. An accidental constraint the table doesn't have.
2. **Iteration order is deliberately randomised.** Range twice, get two orders.
3. Only two values per item; an entry row has more columns than that.

They are used elsewhere in the project, as a set. See section 29.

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

**But not both.** `var t ledger.Transfer` immediately above
`t, found, err := ledger.GetTransfer(...)` declares `t` twice and won't compile.
Pick one — and when the call already produces the value, `:=` is the one.

**Reassignment needs no redeclaration:**

```go
status := http.StatusCreated
if replayed {
	status = http.StatusOK      // plain =, the variable already exists
}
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
func InsertTransfer(db *sql.DB, key string, currency string, amount int64, entries []Entry) (string, bool, error)
```

- `func` is the keyword (Python's `def`).
- Parameters are `name type` — reversed from C. `id int64`, never `int64 id`.
- Return types go in parens after the parameters.
- **Multiple return values** are native, no tuple needed.

`*sql.DB` is a pointer, same `*` as C. `&x` takes an address, same as C. When
something is a pointer and why: section 23.

### The error convention is strict

For anything fallible the last return is an `error`, and **on failure every other
return value is its zero value.** Callers depend on this.

```go
return "", false, fmt.Errorf("begin transaction: %w", err)   // yes
return "could not begin", false, err                          // no
```

The second version puts an English sentence in the slot reserved for the HTTP
response body. If a caller ever ignored the error, a client would receive
`could not begin` as their transfer receipt. Context about what went wrong
belongs *in the error*, not beside it.

**This applies to bools too, even when a truthful non-zero value exists.** The
replay path's error branch returns `false` for `replayed`, despite being
literally on the replay path, because when `err != nil` the other returns are not
defined to mean anything. Decision 0005 has the full argument; the short version
is that a `true` there would let a caller who skipped the error check count
failed lookups as successful replays.

### Watch where the commas are

```go
return "", fmt.Errorf("begin transaction: %w", false, err)   // ✗
return "", false, fmt.Errorf("begin transaction: %w", err)   // ✓
```

The first has two top-level values, not three — `false` landed *inside* the
`Errorf` call. The compiler complains about arity, which masks the second bug:
`Errorf` is variadic, so a format string with one verb and two arguments is not a
compile error, just a mangled message with `%!w(bool=false)` in it. `go vet`
catches that, and `go test` runs `vet` automatically.

### Everything is passed by value

**Every argument in Go is copied.** No exceptions, no reference parameters. If a
function needs to modify the caller's variable, the caller passes its address and
the function writes through the pointer — exactly C.

This is why `Scan(&id)`, `errors.As(err, &pgErr)` and `Decode(&req)` take
addresses (section 11, section 14, section 27).

---

## 9. Errors are values

**Go has no exceptions. Nothing is thrown.** A function that can fail returns its
failure alongside its result, and the caller checks it by hand:

```go
tx, err := db.Begin()
if err != nil {
	return "", false, err
}
```

- **`nil`** = "nothing here", Go's null.
- **`err != nil`** = something went wrong.
- `return "", false, err` — zero values plus the error; the caller decides.
- `return bodyJSON, false, nil` — success. `nil` in the error slot means "no error."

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

(That `(e *PgError)` prefix is a **receiver** — the mechanism that attaches a
function to a type. section 22.)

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

**A consequence worth carrying:** because an interface value already contains a
pointer, you never write `*http.ResponseWriter` or `*error`. section 23.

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

**Every argument in Go is copied** (section 8). Passing `pgErr` hands over a copy of the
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

The same discipline rules out inferring *anything* from a value that has other
reasons to hold it — see section 28 on why "not found" is never `if t.ID == 0`.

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
return "", false, fmt.Errorf("insert entry for account %d: %w", entry.AccountID, err)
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
- no stray trailing space inside the format string; it shows up in every log line

`%w` vs `%v`: `%v` flattens the original to text and the structure is gone
forever. `%w` keeps it, which is what lets `errors.As` and `errors.Is` still
find a `*PgError` several layers up.

**The rule for which to use:** `%w` when *returning* an error to a caller who
might inspect it; `%v` when *printing*, because there is no caller left to
unwrap anything. That is why `store.go` uses `%w` throughout and the HTTP
handlers use `%v` — a handler is the end of the line, converting an error into a
status code and a log line.

`%w` only accepts an `error`. `%v` accepts anything, and `%+v` on a struct adds
field names — useful when debugging.

---

## 13. `defer`

Schedules a call to run **when the function returns — by any path**: early
return, normal return, or panic. Python's `finally` without needing a block.

```go
tx, err := db.Begin()
if err != nil {
	return "", false, err   // no tx exists — nothing to roll back
}
defer tx.Rollback()         // tx is valid from here on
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
(section 17): the guarantee you want is "on every exit path, including a panic," and
`defer` is how you get it without auditing every `return`.

---

## 14. `database/sql`

Standard library, and it contains **no Postgres**. It's an interface — `sql.DB`,
`sql.Tx`, `QueryRow`, `Exec` — defined in terms of a driver supplied separately.
Go ships the shape; you plug in the database (registered via a blank import, section 3).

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
clear error on line one — and for a server, into a failure at startup rather than
on the first request.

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
opening their own — the pool is the thing being shared. It is also why the
`Server` struct (section 22) holds one and hands it to every handler.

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
*first* and then queries on `db` — see `Notes.md` section 5.

**And not every function needs a transaction at all.** `GetTransfer` and
`GetBalance` run single `SELECT`s. A transaction exists to make several
statements atomic; one statement already is, and Postgres wraps it implicitly.
No `Begin`, no `defer Rollback`, nothing to leak.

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

Scanning into struct fields works the same way — `&t.ID` is the address of a
field, no different from the address of a plain variable:

```go
).Scan(&t.ID, &t.Amount, &t.Currency, &t.Status, &t.CreatedAt)
```

**Order must match the SELECT.** Nothing checks the names; get them out of step
and you scan `amount` into `ID`.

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
the `SELECT id` could return an arbitrary one of them. `Notes.md` section 10.

### Aggregates always return a row

The flip side, and it bites in `GetBalance`. `SELECT SUM(...)` returns one row
even when nothing matched, so it **never** produces `sql.ErrNoRows` — meaning it
cannot tell you whether the account exists. An account that was never created and
an account with no entries both report a balance.

Two further details:

- `SUM` over zero rows is **NULL**, not 0, and NULL will not scan into an
  `int64`. Hence `COALESCE(SUM(amount), 0)`.
- Existence therefore needs its own query. `SELECT 1 FROM accounts WHERE id = $1`
  — the presence of a row *is* the answer, so no column needs reading, and a
  throwaway `var exists int` receives the constant.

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
	return "", false, fmt.Errorf("marshal transfer response: %w", err)
}
bodyJSON := string(b)
```

**Returns `[]byte`, not `string`** — serialisation produces bytes by definition,
and most destinations want bytes anyway (`w.Write(b)` for an HTTP response).
`string(b)` and `[]byte(s)` convert freely both ways; the difference is that
strings are immutable. More on what a byte actually is: section 24.

**Why it returns an error at all:** `Marshal` accepts any value, and some can't
be represented — channels, functions, cyclic pointers, NaN floats. A plain
struct of ints and strings will never fail. Check it anyway.

**The reverse is unmarshalling** — bytes back into a struct. section 27.

### Only exported fields are serialised

`encoding/json` uses reflection to walk the struct's fields, and it is another
package, so section 2's rule applies unchanged: it cannot see lowercase fields.

**A struct with all-lowercase fields marshals to `{}` with a nil error.** No
warning, no failure. This is the single most likely JSON bug to lose an hour to.

Note the asymmetry in the ledger's `transferResponse`: the *type* is unexported
(nothing outside the package names it) while its *fields* are exported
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

(Unrelated but confusing when first seen side by side: Go's HTTP server writes
its own `Date:` header in GMT per the HTTP spec, so a response can show
`06:19:30 GMT` in the header and `14:19:30+08:00` in the body. Same instant.)

---

## 16. Quotes — three kinds

```go
"hello"     // string
'h'         // rune — ONE character, like C's char. Cannot hold a string.
`hello`     // raw string, spans multiple lines, no escaping needed
```

**Use backticks for SQL** — it spans lines and contains `'` freely. Also for
struct tags (section 4).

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

Worth stating the converse, since it's the thing you rely on constantly without
noticing: **an ordinary call blocks.** The line after `ledger.InsertTransfer(...)`
does not run until it has returned. Nothing needs arranging for that.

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

**The HTTP server does this for you.** `net/http` runs every incoming request in
its own goroutine (section 25). Fifty simultaneous requests are fifty goroutines each
blocking independently on its own database call — the same situation the
concurrency test builds by hand. Handler code is written as though it were the
only thing running.

### `sync.WaitGroup`

A counter with a blocking wait. Three methods, and that is the whole API:

```go
var wg sync.WaitGroup

wg.Add(1)    // counter +1
wg.Done()    // counter -1
wg.Wait()    // block until the counter reaches 0
```

`var wg sync.WaitGroup` needs no initialisation — the zero value (section 4) is a usable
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
go test ./... -race -count=1     # ... and bypass the result cache (section 19)
```

Silence means pass.

### Make it fail on purpose

A test that has never failed is a test being trusted on faith. Break something
deliberately, watch the test go red, then revert.

Done twice, and the two runs demonstrate opposite things — written up in
`Notes.md` section 10:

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
- **Check the test actually ran.** See section 19 — the first attempt at the 5 August
  experiment returned a cached pass.

---

## 19. Tooling

```bash
cd ~/projects/ledger          # always from the module root, where go.mod lives

gofmt -w ./...                # format everything
go build ./...                # compile all packages; silence = success
go run ./cmd/ledger           # build and run
go test ./... -race           # run every test with the race detector
go vet ./...                  # static checks; runs automatically inside go test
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
like the `ALTER TABLE` hadn't worked. `Notes.md` section 10.

(`go clean -testcache` wipes the cache entirely. Heavier than needed; `-count=1`
is the per-run answer.)

### `gofmt`

- `-w` = **write**. Without it the reformatted source is printed to the terminal
  and the file is untouched.
- bare `gofmt -w` with no path reads stdin and appears to hang.
- run it from the module root or it only sees part of the tree.

It is not optional in Go culture — there's one canonical format and every project
expects it. It fixes spacing, alignment and indentation, but **not naming**:
`created_at` stays `created_at` until you rename it yourself. It also does not
add missing imports; `goimports` is the tool for that.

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

### curl, once there is a server

```bash
curl -i -X POST localhost:8080/transfers \
  -H 'Idempotency-Key: demo-1' \
  -d '{"from_account_id":1,"to_account_id":2,"amount":500,"currency":"SGD"}'
```

- `-i` prints the status line and response headers. Without it you see only the
  body, which hides the entire 201-vs-200 distinction.
- `-X POST` sets the method. `-d` implies POST, so it's often redundant, but
  being explicit costs nothing.
- `-H` adds one header; repeat for more.
- `-d` sends a request body.

Running the same command twice with the same `Idempotency-Key` is the whole
demonstration: `201 Created`, then `200 OK` with an identical body and an
identical `Content-Length`.

---

## 20. The write path as it stands

```go
func InsertTransfer(db *sql.DB, idempotencyKey string, currency string, amount int64, entries []Entry) (string, bool, error) {
	tx, err := db.Begin()
	if err != nil {
		return "", false, fmt.Errorf("begin transaction: %w", err)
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
			return "", false, fmt.Errorf("replay stored response for key %q: %w", idempotencyKey, err)
		}
		return response, true, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("insert transfer row: %w", err)
	}

	// ... marshal the body, insert the entries, UPDATE response_body, COMMIT

	return bodyJSON, false, nil
}
```

Notes:

- `status` is not a parameter — the function decides it. It appears twice
  (SQL literal and struct field); when `failed` becomes reachable that
  duplication becomes a variable.
- Every entry row uses the same `id` from `RETURNING`, which is what makes them
  one transfer.
- The `''` placeholder is overwritten before `Commit`, so no committed row ever
  has an empty response body. Decision 0002.
- The `23505` branch calls `tx.Rollback()` explicitly *before* querying on `db`,
  even though a deferred `Rollback` already exists. Both reasons are in
  `Notes.md` section 5: the transaction is poisoned, and holding it would leak a pool
  connection while asking for a second one.
- The signature returns the body rather than the id, so the JSON is built in one
  place. Decision 0003.
- The bool is `false` on a first write, `true` on a replay, and `false` on every
  error path. Decision 0005 — and see section 28 for why the error path is `false`
  despite being on the replay branch.
- **Nothing in this function enforces idempotency.** Measured on 5 August: with
  the `UNIQUE` constraint dropped and this code unchanged, fifty concurrent calls
  produced fifty transfers and no errors. The `23505` branch handles a rejection;
  it cannot produce one.

### Bugs hit while writing it

Worth keeping, because each has a general lesson:

| bug | lesson |
|---|---|
| `errors.As(err, pgErr)` | out-parameters need the **address** (section 11) |
| `SELECT ... RETURNING` | `RETURNING` belongs to `INSERT`/`UPDATE`/`DELETE`, not `SELECT` |
| re-querying on `tx` after failure | a failed transaction returns `25P02` for everything until rollback |
| `return "could not begin", err` | on failure, every non-error return is its **zero value** (section 8) |
| `return bodyJSON, true, nil` on the first write | a bool that is `true` on both paths is a constant, and carries no information |

---

## 21. Naming conventions

- **camelCase**, not snake_case. `idempotencyKey`, not `idempotency_key`.
  Underscores read as foreign in Go. `CreatedAt`, never `Created_at`.
- `err`, `tx`, `wg`, `db`, `w`, `r`, `mux` are near-universal names — using
  anything else looks odd.
- Short names for short scopes (`e`, `i`, `tx`, `s`); longer names for wider ones.
- Acronyms stay capitalised **whole**: `ID` not `Id`, `AccountID` not
  `AccountId`, `URL` not `Url`, `HTTPServer` not `HttpServer`.
- Test functions describe the property, not the function under test:
  `TestConcurrentIdempotency`, not `TestInsertTransfer2`.
- Booleans are named for the **outcome**, not the mechanism. `replayed`, not
  `duplicateKey` — the error branch is a case where the mechanism fired and the
  outcome did not, so a mechanism name would be wrong there.
- Handlers: `handleCreateTransfer`, `handleGetTransfer`, `handleGetBalance` —
  verb plus what it acts on, matching the route.

---

## 22. Methods and receivers

A **method** is a function attached to a type. The attachment is the little
parameter list before the function name:

```go
func (s *Server) handleCreateTransfer(w http.ResponseWriter, r *http.Request) {
	// s.db is available in here
}
```

`(s *Server)` is the **receiver**. It says: this function belongs to `*Server`,
and inside the body `s` is the particular one it was called on.

Roughly Python's `self`, with two differences: you choose the name, and it is
declared in the signature rather than being the first ordinary parameter.

```python
class Server:
    def __init__(self, db):
        self.db = db
    def handle_create_transfer(self, w, r):
        self.db ...
```

Go has no `class` keyword. You declare a struct, then attach functions to it one
at a time, possibly in different files. A method can be attached to any type
defined in the same package — not just structs.

### Calling one

```go
srv := NewServer(db)
srv.handleCreateTransfer(w, r)   // called
srv.handleCreateTransfer         // a method VALUE — not called
```

The second form matters. `srv.handleCreateTransfer` with no parentheses is a
*value*: a function already bound to that particular `srv`, which can be stored
in a variable or passed to something else. That is exactly what registering a
route does (section 26), and it is why the mux line has no `()` on the handler.

### Constructors are a convention, not a feature

Go has no `__init__`. What it has is a plain function returning the type:

```go
func NewServer(db *sql.DB) *Server {
	return &Server{db: db}
}
```

`&Server{...}` takes the address of a composite literal. Go handles the
allocation; unlike C there's no decision about stack versus heap to make, and no
`malloc` to match with a `free`.

The naming convention is `New<Type>`, or just `New` when the package is named
after the thing it constructs.

### Why the receiver is a pointer here

Same reasons as section 23. `Server` holds a pool, of which there should be exactly one,
so copying it per call would be wrong the moment the struct gains mutable state.
Value receivers are fine for small immutable types; pointer receivers are the
default for anything holding a resource.

A practical rule: **be consistent within one type.** Mixing value and pointer
receivers on the same struct is legal and confusing.

### The problem this solves

`net/http` fixes the handler signature at `(w, r)`. There is no third parameter,
so the database cannot be passed in. Three ways to get it there:

| | how | why not |
|---|---|---|
| package-level `var db` | a global | invisible dependency; tests share one; nil until `main` remembers to set it |
| closure | `func handle(db) http.HandlerFunc` returning the handler | fine, but every new dependency is threaded through every handler signature |
| **struct + methods** | `db` is a field, handlers are methods | chosen |

The global is the one worth being able to argue against. `handleCreateTransfer(w, r)`
says nothing about needing a database — you find out by reading the body. With
several handlers and several globals, "what does this package require to run?"
has no answer short of reading all of it. **A global is an invisible parameter
that every function in the package accepts and none of them declare.**

For three handlers all needing exactly the same `db`, the struct wins: one field,
one wiring site, and an obvious home for a logger or a config value later. The
closure's advantage is precision — a handler that needs only `db` cannot touch
anything else, because nothing else is in scope — which matters more when
handlers need genuinely different things.

Only `NewServer` is exported. Nothing outside the package names the handlers
individually, and the `db` field is lowercase so nothing can reach in and swap
the pool.

---

## 23. Pointers — when something is one, and why

Start from section 8: **every argument is copied.** A pointer is therefore never
decoration; it is there because copying would be wrong. Three reasons, in rough
order of how often they apply.

**1. The callee must modify the caller's variable.**

```go
Scan(&id)                  // writes the column into your id
errors.As(err, &pgErr)     // writes the struct pointer into your pgErr
Decode(&req)               // writes the parsed JSON into your req
```

Straight out-parameters, identical to `scanf("%d", &x)`. Without the address you
hand over a copy and the write lands nowhere.

**2. The value *is* a shared resource, and a copy would be a second one.**

`*sql.DB` is the clearest case — it's a pool with internal locking, and copying it
gives you two pools that don't know about each other (section 14). `*sync.WaitGroup` is
the same: copy it and your goroutines decrement a different counter than `Wait`
is watching.

**3. The struct is large and copying per call is waste.**

`*http.Request` — dozens of fields, headers, a body reader. This reason is the
weakest; the first two are about correctness, this one is about cost.

### Interfaces are never pointers

```go
func handle(w http.ResponseWriter, r *http.Request)
```

That asymmetry is the thing that makes pointers look arbitrary, and it isn't.
`http.ResponseWriter` is an **interface**, and an interface value already contains
a pointer in its data half (section 10). `*http.ResponseWriter` would be a pointer to a
pointer and is essentially always a bug.

Same for `error`, `http.Handler`, and every other interface. **No star on an
interface** removes most of the apparent randomness.

### How you know

Mostly you don't decide — the library did, and its signature tells you:

```go
sql.Open(...) → *sql.DB      // returns a pointer, so you hold a pointer
db.Begin()    → *sql.Tx
func TestX(t *testing.T)     // fixed by go test
```

For your own types the question is only: does anything need to modify it, or is
there meant to be exactly one? `Entry` is neither — two int64s, read-only — so
`[]Entry` with no stars anywhere. `Server` holds a pool, so `*Server`.

**Rule of thumb: small, immutable, self-contained → value. Modified, unique, or
genuinely large → pointer. Interface → never a pointer.**

---

## 24. Bytes and strings

A **byte** is eight bits. Go's `byte` is an alias for `uint8` — an 8-bit
**unsigned** integer, so 0 to 255 rather than −128 to 127.

Unsigned because a byte of raw data isn't a quantity, it's a bit pattern. Asking
whether the third byte off a socket is negative is a category error; the natural
range is "all 256 patterns, in order." Contrast `amount int64`, which *is* a
quantity and where the sign is load-bearing — it's what carries direction in the
entries table.

`[]byte` is a slice of those. In C terms: `unsigned char *` plus a length, except
the length travels inside the slice header instead of being a separate variable
you have to keep correct.

### `string` vs `[]byte`

Same bytes underneath. The difference is that a **string is immutable** — once
made, no character can be changed — while a `[]byte` can be written to.

Converting copies, in both directions:

```go
b := []byte("hello")   // allocates, copies 5 bytes
s := string(b)         // allocates, copies back
```

Cheap, but not free. **No conversion changes the format.** JSON stays JSON; only
the Go type wrapping it changes. `string(b)` doesn't make anything "readable"
that wasn't already — printing the `[]byte` with `%s` shows identical text.

### Where this shows up in the ledger

```
json.Marshal(body)   → []byte    the JSON, as bytes
string(b)            → string    same bytes, stored in a TEXT column
[]byte(body)         → []byte    same bytes again, written to the socket
```

Two copies, both pure overhead, and both downstream of one decision: the column
is `TEXT` (decision 0002, so replay is byte-exact and `jsonb` can't reorder
keys). `database/sql` scans `TEXT` into a `string`, so the replay path must
produce a string, so `InsertTransfer` must return one.

`GET /transfers/{id}` doesn't pay it — `Marshal` hands back `[]byte` and
`w.Write(b)` takes `[]byte` directly.

`BYTEA` and scanning into `[]byte` would remove the round trip entirely, at the
cost of making `response_body` unreadable in psql. Not worth it.

### Why sockets want bytes

`w.Write` writes to a network connection, and a connection carries bytes.
Immutability is a promise that means nothing to a socket, so the interface is
defined at the lower level. Same reason `json.Marshal` returns `[]byte`.

### The UTF-8 consequence

Go source is UTF-8, so a string's bytes are the UTF-8 encoding of its characters.
ASCII is one byte per character; anything else isn't. `"café"` is 4 characters
and **5 bytes**.

So `len(s)` counts bytes, and `s[0]` yields a byte, not a character. That is what
`rune` (section 16) is for — one Unicode code point. Ranging over a string yields runes;
indexing yields bytes.

Doesn't bite here — the JSON is ASCII — but it's why Go has three things
(`byte`, `rune`, `string`) where Python has two.

---

## 25. `net/http` — handlers

A **handler** is a function that receives one request and writes one response.
The signature is fixed, the same way `func TestX(t *testing.T)` is:

```go
func (s *Server) handleCreateTransfer(w http.ResponseWriter, r *http.Request) {
}
```

- `r` — the incoming request. Headers, body, method, path. Read-only as far as
  you're concerned.
- `w` — where the response goes. **Not a return value.** You write into it.

### A handler returns nothing

This is the asymmetry to internalise, and it's the source of the first compile
error everyone hits:

```go
return "", false, fmt.Errorf(...)   // ✗ too many return values
```

Inside `InsertTransfer` you return values to a caller. Inside a handler there is
no caller waiting for a value — there is a client waiting for bytes. `return`
means only *stop here*.

```go
http.Error(w, "invalid JSON body", http.StatusBadRequest)
return
```

**Write, then return.** Every validation failure needs both. Miss the `return`
and execution falls through into the next check, which writes a *second* status
code to the same response — Go logs `superfluous response.WriteHeader call`,
ignores it, and the client gets the first status with the wrong body. Worse, if
the remaining checks pass, a request you already rejected carries on into the
database.

And a handler that returns without writing anything sends a bare `200` with an
empty body. Silence is not neutral.

### Who calls it

Nobody in your code. Go's server accepts the connection, spawns a goroutine, asks
the mux which handler matches, and calls it. **Your handler runs because a request
arrived, not because something called it.** That inversion is the shape of every
server framework; Go's is just unusually thin.

### `http.Error`

```go
http.Error(w, "Idempotency-Key header required", http.StatusBadRequest)
```

A helper doing three jobs: sets `Content-Type` to plain text, writes the status
code, writes the message as the body. Note the argument order — message *before*
code, which is the opposite of how you'd say it aloud.

### Status constants

`http.StatusBadRequest` is `400`. The literal compiles identically; use the name,
because `http.StatusPaymentRequired` is 402 and nobody remembers that, and a
typo'd `404` for `400` is invisible in review.

| code | constant | used for |
|---|---|---|
| 200 | `StatusOK` | a read, or a replayed write |
| 201 | `StatusCreated` | a first write |
| 400 | `StatusBadRequest` | the request is malformed |
| 404 | `StatusNotFound` | no such row |
| 405 | `StatusMethodNotAllowed` | the mux sends this for you |
| 500 | `StatusInternalServerError` | something broke on our side |

The names are mechanical: the spec's reason phrase, MixedCased, prefixed
`Status`.

### Reading headers

```go
key := r.Header.Get("Idempotency-Key")
if key == "" {
	http.Error(w, "Idempotency-Key header required", http.StatusBadRequest)
	return
}
```

An HTTP request is headers, a blank line, then a body:

```
POST /transfers HTTP/1.1
Content-Type: application/json
Idempotency-Key: abc-123

{"amount": 500, "currency": "SGD"}
```

Headers are metadata *about* the request; the body is what you want done. That's
why the idempotency key is a header — `{"amount":500}` fully describes the
transfer, while the key describes the *attempt*. Different layer. Same reason
`Content-Type` isn't inside the JSON.

`Get` returns `""` for an absent header — no error, no second return value — so
missing and empty are indistinguishable. Both are invalid here, so it doesn't
matter.

### Every request gets its own goroutine

`net/http` runs each request concurrently (section 17). Fifty simultaneous POSTs are
fifty goroutines, each blocking on its own `InsertTransfer` — which is the
production version of what the concurrency test builds by hand. Handler code is
written as if it were alone; the shared `*sql.DB` is safe for exactly this.

---

## 26. `net/http` — the mux and routing

A server on one port receives *every* request sent to it. Something must decide
which function handles each. That's the **mux** (multiplexer; "router" elsewhere).

It is a lookup table — pattern in, handler out:

```go
func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /transfers", s.handleCreateTransfer)
	mux.HandleFunc("GET /transfers/{id}", s.handleGetTransfer)
	mux.HandleFunc("GET /accounts/{id}/balance", s.handleGetBalance)
	return mux
}
```

`HandleFunc` adds one row. It is called at startup and never again — **nothing in
your code ever calls the mux.** You build it, hand it to `ListenAndServe`, and Go
consults it per request:

```
request arrives on :8080
  → Go accepts it, spawns a goroutine
  → asks the mux which handler matches "POST /transfers"
  → calls it with (w, r)
```

Routing is in the standard library, which is unusual and one of the reasons Go is
common for services.

### Method in the pattern

`"POST /transfers"` — verb and path in one string. Go 1.22+; before that the
pattern was path-only and every handler checked `r.Method` by hand. A consequence
worth knowing: `GET /transfers` now gets an automatic **405** without a line of
code.

### Wildcards

`{id}` matches exactly one path segment and remembers what it matched:

```
pattern:  GET /transfers/{id}
request:  GET /transfers/489     →  id = "489"
```

```go
idStr := r.PathValue("id")
```

The name in the braces and the name in `PathValue` must agree.

**One segment, not more.** `/transfers/489/entries` does *not* match — which is
useful, since `GET /transfers/{id}/entries` can be registered separately.

Wildcards exist because you obviously can't register a route per transfer; the
ids don't exist until someone POSTs.

**Always a string.** URLs are text, so `/transfers/banana` matches the pattern
perfectly happily and gives `id = "banana"`. The mux does no type checking —
getting to the right handler is its job, and validating the content is yours.

### `strconv`

```go
id, err := strconv.ParseInt(idStr, 10, 64)
if err != nil {
	http.Error(w, "invalid transfer id", http.StatusBadRequest)
	return
}
```

`10` is the base, `64` the bit size — matching `int64`. Anything unparseable is a
client mistake, so 400, and no log line: a typo'd URL isn't a server event.

### Returning `http.Handler`

`Routes()` returns the interface, not `*http.ServeMux`. `main` never learns which
router is involved, so it could be swapped, or wrapped in logging middleware,
without touching the caller. No star, because it's an interface (section 23).

### Wiring it in `main`

```go
srv := httpapi.NewServer(db)

log.Println("listening on :8080")
if err := http.ListenAndServe(":8080", srv.Routes()); err != nil {
	log.Fatal(err)
}
```

- `srv.Routes()` **is** called — parens — because you want the table it builds.
- `s.handleCreateTransfer` inside `Routes` is **not** called — no parens — because
  you want the function itself (section 22).
- `ListenAndServe` **blocks forever**. It is the last line for a reason, and only
  returns if the server dies, which is why it's still error-checked.
- `":8080"` binds all interfaces; `"localhost:8080"` would bind loopback only.

`main` now does exactly what section 1 says it should: read config, open the database,
start the server.

**What this version lacks:** graceful shutdown. Ctrl-C kills in-flight requests.
Nothing corrupts — Postgres rolls back when the connection drops — but the client
gets no response. `http.Server` with `Shutdown` and a signal handler is the fix;
out of scope, named in the README.

---

## 27. Reading a request, writing a response

The shape every handler follows:

```
read headers / path      → 400 on anything missing or unparseable
decode the body          → 400
validate the fields      → 400
call the store           → 500 on error, 404 on !found
marshal and write        → 200 / 201
```

Everything above the store call is cheap and fails fast. Nothing touches the
database until the request is known to be coherent.

### Decoding — bytes to struct

```go
type createTransferRequest struct {
	FromAccountID int64  `json:"from_account_id"`
	ToAccountID   int64  `json:"to_account_id"`
	Amount        int64  `json:"amount"`
	Currency      string `json:"currency"`
}

var req createTransferRequest
if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
	http.Error(w, "invalid JSON body", http.StatusBadRequest)
	return
}
```

- `var req`, then `&req` — `Decode` writes into your variable, so it needs the
  address (section 23). `var` because there's nothing to infer from.
- `NewDecoder(r.Body).Decode` rather than `json.Unmarshal`, which would need the
  whole body read into memory first. For four fields it makes no difference; it's
  the idiom because request bodies aren't always small.
- **The error message is deliberately vague.** The real error says things like
  `cannot unmarshal string into Go struct field .amount of type int64`, naming
  your internal types. Don't hand that to a client.

**Type checking is free.** `"amount": "cat"` fails here because the field is
`int64`. The declaration is the validation; there is no separate check to write.

**But `{}` decodes cleanly.** Every field gets its zero value and no error is
returned — `encoding/json` cannot distinguish missing from zero. So validation
has to do all the remaining work.

### The request shape is not the storage shape

The wire format names a `from` and a `to`; the schema deliberately does not
(decision 0001). Not a contradiction — the handler translates:

```go
entries := []ledger.Entry{
	{AccountID: req.FromAccountID, Amount: -req.Amount},
	{AccountID: req.ToAccountID, Amount: req.Amount},
}
```

Those two lines are the only place in the system that assumes a transfer has
exactly two legs. `InsertTransfer` never learns about it.

### Validation

```go
if req.FromAccountID == req.ToAccountID { ... 400 }
if req.Amount <= 0                       { ... 400 }
if !allowedCurrencies[req.Currency]      { ... 400 }
if req.FromAccountID <= 0 || req.ToAccountID <= 0 { ... 400 }
```

`<= 0`, not `< 0` — zero is not a valid transfer, and `{}` produces exactly that.

What is *not* checked: whether the accounts exist. That would be a `SELECT`
followed by a write, which is check-then-insert with the same window the whole
idempotency argument rejects. The foreign key is evaluated at the moment of
writing with no gap. The cost is that a nonexistent account surfaces as a 500
rather than a 400 — named in the README, fixable by catching `23503` the way
`23505` is caught.

The `<= 0` id check is not the same thing: it rejects an obviously malformed
request without asking the database anything.

### Structs at the boundary

`ledger.Transfer` (no tags, scanned from columns) and `httpapi.transferResponse`
(tags, marshalled to JSON) are near-identical, and that is deliberate:

```
ledger.Transfer            a row.   no tags.  ledger owns it.
httpapi.transferResponse   the JSON. tags.    httpapi owns it.
```

Put tags on `Transfer` and the package that knows about SQL starts deciding what
clients see. The handler converts between them — five boring field assignments.

The cost is real: adding a field means touching both. At five fields that's
cheap; at thirty it's where people reach for a mapping library, and the tradeoff
genuinely shifts.

### Writing the response — order is strict

```go
w.Header().Set("Content-Type", "application/json")
w.WriteHeader(status)
w.Write(b)
```

1. Headers
2. Status code
3. Body

`WriteHeader` sends the status line **and everything currently in the header
map**. Set `Content-Type` after it and it is silently dropped. It can only be
called once.

**And `Write` implicitly calls `WriteHeader(200)`** if you haven't. So forgetting
the status doesn't fail loudly — it gives you a 200, which for a first write that
should have been 201 looks almost right.

`w.Write` returns `(int, error)`, both conventionally ignored: if the connection
dropped mid-write there is nothing useful to do.

### The 200 / 201 split

```go
status := http.StatusCreated
if replayed {
	status = http.StatusOK
}
```

Body identical either way; only the status line differs. The client shouldn't
branch on it — a client behaving differently on retry is what idempotency
eliminates — but a replay means some caller never received its first response,
and that's worth having in the access log. Decision 0005.

---

## 28. Checking errors in the right order

Two ordering rules, both of which produced real bugs.

### Specific before general

```go
if errors.Is(err, sql.ErrNoRows) {      // ← the specific case FIRST
	return Transfer{}, false, nil
}
if err != nil {                          // ← the catch-all second
	return Transfer{}, false, fmt.Errorf("query transfer %d: %w", id, err)
}
```

Reverse them and the `errors.Is` branch is **unreachable**, because
`sql.ErrNoRows` is itself a non-nil error and satisfies `err != nil`. Nothing
warns you; the code compiles, and every missing transfer returns 500 instead of
404.

Same pattern as the `23505` check sitting above the general `if err != nil` in
`InsertTransfer`.

### Assigned and never checked

```go
err = db.QueryRow(...).Scan(&sum)
return sum, true, nil                    // ✗ err silently discarded
```

Legal Go. `go vet` does not catch it — an assigned-but-unread `err` is only a
compile error for `:=` on a genuinely new variable, and here `err` already exists
from the previous query.

The consequence is the worst kind: a failed `SUM` returns `0, true, nil`, and the
handler reports a balance of zero on a database error. Not a crash — a wrong
answer, delivered confidently.

**Every fallible call gets its own check** (section 9) means *every* one, including the
second and third in the same function.

### "Not found" is not an error

The store catches `sql.ErrNoRows` and converts it to a bool:

| err | found | meaning | status |
|---|---|---|---|
| non-nil | false | the query failed | 500 |
| nil | false | no such row | 404 |
| nil | true | here it is | 200 |

Two signals checked in order, not one splitting three ways. The **error**
separates broke-from-worked; the **bool** separates found-from-absent within the
worked case. Note the middle row's `nil` — asking for transfer 999999 is a
perfectly successful query that matched nothing.

Why not `errors.Is` in the handler: it would make `httpapi` import
`database/sql` vocabulary to know what a 404 is.

Why not `if t.ID == 0`: zero is also what you get from a field never scanned, a
NULL column, or an unpopulated struct. The signal would be indistinguishable from
an accident — the same objection as matching on an error's message text instead
of its SQLSTATE (section 11). It also depends silently on ids being `GENERATED ALWAYS AS
IDENTITY` starting at 1.

**Don't reconstruct downstream what was known upstream.** The store saw
`ErrNoRows`; having the handler infer it from a zero field is strictly worse
information. Decision 0006.

### The same move, three times

| | database signal | caught in | handler sees |
|---|---|---|---|
| `InsertTransfer` | SQLSTATE `23505` | `store.go` | `replayed = true` → 200 |
| `GetTransfer` | `sql.ErrNoRows` | `store.go` | `found = false` → 404 |
| `GetBalance` | `sql.ErrNoRows` | `store.go` | `found = false` → 404 |

In all three the handler's `err != nil` means exactly one thing: something
genuinely broke.

### Log server errors, don't return them

```go
if err != nil {
	log.Printf("get transfer %d: %v", id, err)
	http.Error(w, "internal error", http.StatusInternalServerError)
	return
}
```

Detailed to you, opaque to them — the raw error can name tables, columns, or a
connection string. `%v` not `%w`, because you're printing (section 12).

Use one message for every 500 in the package. `"database error"` in one handler
and `"internal error"` in another tells a client which subsystem failed, which is
information they have no use for and you'd rather not publish.

---

## 29. Maps as sets

Go has no set type. The idiom is a map with a throwaway value:

```go
var allowedCurrencies = map[string]bool{
	"SGD": true,
	"USD": true,
	"EUR": true,
}

if !allowedCurrencies[req.Currency] {
	http.Error(w, "unsupported currency", http.StatusBadRequest)
	return
}
```

This works because of zero values (section 4). **Reading a missing key doesn't error or
panic** — it returns the value type's zero, and for `bool` that's `false`. So
`allowedCurrencies["xyz"]` is `false` and `!false` is `true`.

Absence and present-but-false are indistinguishable, which for a set is exactly
what you want.

### The two-value form

```go
v, ok := m[k]   // ok reports whether the key was present
```

Needed when the values are meaningful — a `map[string]int` where `0` is a
legitimate stored value. For a set, it isn't.

### `var` at package level

`:=` only works inside a function (section 7). Declaring it at package level also builds
the map once rather than per request.

### `map[string]struct{}`

Some codebases use an empty struct, which occupies zero bytes where a bool takes
one. It costs the clean `!m[k]` form — you must use the two-value version — for a
saving of three bytes. `bool` is clearer and more common.

### On duplicating the list

The same three currencies appear in a `CHECK` constraint in the schema. That's
deliberate, not an oversight: the database is authoritative and the map exists to
turn a 500 into a 400. If they drift, the map rejects something the schema would
have accepted — a visible, harmless false 400 — and the reverse cannot happen.
Decision 0007.


---

> Paste everything below this line at the **end** of `docs/Learning/Go.md`,
> after section 29. Sections 1–29 are unchanged, which is why this is a fragment
> rather than a full file — Go.md only grows at the bottom.

---

## 30. Reading many rows — cursors, and returning a set

section 14 covered `QueryRow` (exactly one row) and `Exec` (none). The third shape is
`Query`, for when the answer is a set whose size you don't know in advance.

```go
rows, err := db.Query(`
	SELECT transfer_id, SUM(amount)
	FROM entries
	GROUP BY transfer_id
	HAVING SUM(amount) <> 0`)
if err != nil {
	return nil, fmt.Errorf("query unbalanced transfers: %w", err)
}
defer rows.Close()
```

### `*sql.Rows` is a cursor, not a list

The name misleads slightly. `Query` does not return the rows — it returns a
handle to a result set **still sitting on the server**, which you walk one row at
a time. Nothing is in memory until you ask for it.

That is why `Scan` works identically to the `QueryRow` version: you are scanning
whichever row the cursor is currently parked on.

Python's `cursor.fetchall()` gives you a list; `cursor` itself is closer to this.
The C analogy is a `FILE *` — a position in something you read forward through,
not the contents.

### The loop

```go
var bad []Discrepancy

for rows.Next() {
	var d Discrepancy
	if err := rows.Scan(&d.TransferID, &d.Sum); err != nil {
		return nil, fmt.Errorf("scan unbalanced row: %w", err)
	}
	bad = append(bad, d)
}

if err := rows.Err(); err != nil {
	return nil, fmt.Errorf("iterate unbalanced rows: %w", err)
}
return bad, nil
```

`rows.Next()` advances the cursor and reports whether there was anything to
advance to. One pass of the body = one row. It returns `false` when the rows run
out.

**And also when something breaks mid-stream.** A dropped connection, a decode
failure — both end the loop exactly the way running out of rows does. From inside
the loop the two are indistinguishable.

### `rows.Err()` is not optional

That ambiguity is what the check after the loop is for. Skip it and a truncated
result set returns a short slice with a **nil error**: reconcile reports two
broken transfers when there were nine, or reports a clean ledger having never
read it.

Same failure family as section 28's assigned-and-never-checked `err` — not a crash, a
wrong answer delivered confidently. Worse here, because the wrong answer is
"everything is fine."

### `defer rows.Close()`

An open cursor holds a connection out of the pool, exactly as an open transaction
does (`Notes.md` section 7). Leak enough and the next query waits forever with nothing
in the logs.

Placed immediately after the error check, for section 13's reason: `rows` is nil if
`Query` failed, and putting the `defer` on the very next line makes an early
`return` between the two impossible by construction.

(`Close` is idempotent and the loop's normal exit closes the cursor anyway. The
`defer` is for the paths that leave early — every `return` inside the loop.)

### The zero value of a slice is `nil`

```go
return nil, fmt.Errorf(...)
```

Not `[]int64{-1}`, not `[]Discrepancy{}`. section 8's rule unchanged: on failure every
non-error return is its zero value, and for a slice that is `nil`.

A sentinel like `-1` would be the slice version of `return "could not begin", err`
— a real, printable value sitting in a slot the caller is meant to ignore. `nil`
is safe in a way the sentinel isn't: `len(nil)` is 0 and ranging over it does
nothing, so even a caller who skips the error check sees "no results" rather than
a phantom one.

`var bad []Discrepancy` starts as nil, and `append` on a nil slice allocates on
first use. So the empty-result path returns nil without any special handling —
the same value as the error path, which is fine, because the error is what
distinguishes them.

### Returning a set: slice of structs

Two values per result and only one element type available. section 4's answer:

```go
type Discrepancy struct {
	TransferID int64
	Sum        int64
}
```

Scan straight into the fields — `&d.TransferID` is the address of a field, no
different from the address of a plain variable (section 14). `append` then copies the
struct into the slice, so reusing one `d` across iterations would not corrupt
earlier elements; declaring it inside the loop is tidiness, not correctness.

**Exported fields**, because `cmd/reconcile` is a different package and has to
read them to print them (section 2). The type is exported for the same reason — unlike
`transferResponse`, which nothing outside `package ledger` names.

**One field is not a struct.** `TransfersWithoutEntries` returns `[]int64`. A
single-field struct carries exactly what the field carries, and costs every call
site a longer expression. Add the struct when a second field appears.

### Why not a map

`map[int64]int64` fits the id-to-sum case exactly, and is wrong:

**Go randomises map iteration order deliberately** (section 5). Not "unspecified" —
actively randomised at the start of every `range`, so that nobody can accidentally
depend on an order that a future runtime change would break.

For a command whose output gets diffed or pasted into a ticket, printing the same
discrepancies in a different order each run is a real cost. A slice is indexed;
its order is fixed by `append`.

Worth being precise about what's ordered, since the two get conflated: the
**struct** is one result and has nothing to order. The **slice** is the
collection, and it is the slice that a map would have replaced.

(For contrast: Python dicts have preserved insertion order since 3.7. The "dicts
are unordered" instinct is out of date there and correct — emphatically — in Go.)

The order you actually get is whatever Postgres returns, which is its own
non-guarantee. `ORDER BY transfer_id` is the honest fix if stable output ever
matters.

---

## 31. Exit codes

A CLI's return value to the shell is an integer: 0 succeeded, anything else
didn't. `make`, CI, and `&&` all branch on it, and nothing reads your log lines.

```go
if !clean {
	os.Exit(1)
}
```

**Falling off the end of `main` exits 0.** So `os.Exit(0)` as a last line says
something already true. Most Go omits it.

### `os.Exit` does not run deferred functions

The one thing worth knowing. `defer db.Close()` is skipped entirely.

Harmless in a process about to die — the OS reclaims the socket — but the habit
generalises badly, because it also skips flushing buffers and removing temp
files. If you need both cleanup and a non-zero code, the idiom is `main` calling
a `run() error` and exiting on its result.

`log.Fatal` is `log.Print` plus `os.Exit(1)`, so it has the same property, plus
one more consequence: **it stops immediately.** Use it where there is genuinely
nothing left to do — the database won't open, a check couldn't run. Using it to
report a *finding* means the first finding suppresses everything after it, and
whoever is fixing the problem discovers the second one only after fixing the
first and re-running.

The shape for a command with several checks:

```go
clean := true

for _, d := range unbalanced {
	log.Printf("transfer %d entries sum to %d, want 0", d.TransferID, d.Sum)
	clean = false
}
// further checks, same pattern

if !clean {
	os.Exit(1)
}
log.Println("reconcile: no discrepancies found")
```

Each check reports and lowers the flag; the exit decision happens once. A third
check touches neither the flag nor the ending.

The success line sits *after* the exit check rather than in an `else` — if
`os.Exit` fires, nothing below it runs, so there is no branch to write.

**Print something on success.** A command that exits silently is
indistinguishable from one that didn't run.

### Checking it from the shell

```bash
go run ./cmd/reconcile ; echo $?
```

`$?` holds the exit status of the last command. Worth typing every time while
developing, because the log line and the exit code are independent — the message
can be right while the number is wrong, and CI reads only the number.

### The bug this shape had

`clean := true`, never assigned `false`. Compiled, ran, exited 0 on every possible
input including a fully corrupted database.

Fourth appearance of the same structural mistake — see decision 0008's table.
Nothing catches it: not the compiler, not `go vet`, and not a run against a
healthy database, which exits 0 and looks exactly right. Only a run against a
deliberately broken one can tell a working check from a constant.

### One log line that lies

Unrelated but found the same afternoon:

```go
log.Println("listening on :8080")
if err := http.ListenAndServe(":8080", srv.Routes()); err != nil {
	log.Fatal(err)
}
```

With a server already on the port, the output is:

```
listening on :8080
listen tcp :8080: bind: address already in use
```

The first line printed before the bind was attempted. It is a statement of
intent, not a confirmation — the same category as `clean := true`, a message that
appears regardless of whether the thing it describes happened.