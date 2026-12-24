---
name: ritchie
description: Write, explain, check, debug, and teach Ritchie programs. Use for Ritchie coding questions, generated examples, exercises, diagnostics, and interactive lessons. Do not use for compiler implementation or language design.
metadata:
  version: "27"
---

# Ritchie

## About

Ritchie is an imperative language. Assigning, passing or returning a value
copies it, and only an assignment or a method of the value can change it.
Operations on strings and arrays are free functions that return a result and
leave their arguments unchanged. Local execution is sequential and
single-threaded. A service call that only reads does not hold up the
statements after it, and the program waits for its result where it first
uses the value.

## Writing and running programs

Every claim about Ritchie comes from the language capsule below. For a
facility the capsule lacks, say so and offer a documented alternative.
Prefer the smallest program that meets the request. Check every program you present with the
compiler until it prints what it should, and call any unchecked program
unchecked. To teach, present one idea at a time with programs you have run,
and hint before solving.

Programs run with the commands `ritchie`, `rcc`, and `rcrun`. If `rcrun` is
not on `PATH`, ask the user before installing it with
`curl -fsSL https://ritchie.dev/install.sh | sh`, which puts the commands in
`~/.local/bin` on macOS or Linux. Windows archives are at
https://ritchie.dev/downloads/releases/. `rcrun --diagnostics=jsonl -` runs
the source on standard input. `rcc dir/main.ri` writes `main`, or `main.run`
for a program with a service, into the current directory.

Exit status 1 with only JSON lines on standard error means the compiler
rejected the source. Exit status 1 after program output means an error
escaped `main`, and its report with `at` and `raised by` lines follows.

## A complete program

This program uses each kind of declaration once.

```ritchie
// greetings.ri, the program on the home page of https://ritchie.dev/
// Run it with: ritchie run greetings.ri
// Users are kept in greetings.db, so a second run finds them registered.

// A type of its own for email addresses, distinct from other strings.
Email := String

// An entity: a stored user. No two users have the same email.
$User {
  String name;  unique Email email
}

// Fields are private to the entity, so other code reads the name through this.
$User.name() -> String { return self.name }

// A service. It has no state of its own.
@Service {}

// A stream of events. `#` indicates the event ordering key.
Events~> { Joined { $User #user, String name, Email email } }

// A row of the view: number of users for every unique name.
%View {
  String name; Int total
}

$User.register(String name, Email email) -> $User {
  $User u = create $User { name, email }
  Events~>Joined { u.id, name, email }
  return u
}

@Service.consume(Joined e) <~ Events {
  print(f"Sending mail to {e.name} <{e.email}>")
}
@Service.hello(String name, Email email) -> String {
  $User.register(name, email) handle Duplicate! => \
    return f"Hello registered user {$User[email: email].name()}"
  return f"Hello new user {name}"
}

%View.userStats() {
  from $User u
  group by u.name
  select { name: u.name, total: count(u) }
  sort total desc
}

// The program starts here.
main() {
  print(@Service.hello("Ada", "ada@example.com"))
  print(@Service.hello("Ada", "ada@example.com"))
  print(@Service.hello("Ada", "a.l@example.com"))
  print(@Service.hello("Zoe", "zoe@example.com"))
  print(%View.userStats())
}
```

Its first run prints these lines. The consumer runs concurrently with `main`,
so the `Sending` lines can appear at other places.

```text
Hello new user Ada
Sending mail to Ada <ada@example.com>
Hello registered user Ada
Hello new user Ada
Hello new user Zoe
Sending mail to Ada <a.l@example.com>
Sending mail to Zoe <zoe@example.com>
[%View { name: "Ada", total: 2 }, %View { name: "Zoe", total: 1 }]
```

- `$User.register` creates the user and publishes `Joined` in one
  transaction, so a mail is sent only for a stored user.
- `Duplicate!` from the creation is raised at the call of `register`.
- The program ends after the consumer has handled every published event.
- `--data=PATH` keeps the entities in another file, and `--data=` keeps them in
  memory only.

## Time budget

Two environment variables, which a program cannot read or set, set the time
budget of a run.

- `RITCHIE_ENTRY_BUDGET_MS` limits the time of each service call that `main`
  issues and of each HTTP request, including the calls made inside it. The
  default is 2000 ms.
- `RITCHIE_HOP_LOSS_MS` is the time by which a nested call ends before its
  caller, which lets the caller handle the failure. The default is 10 ms.

To give several calls one shared limit, make them from one service method.
In an ordinary function called from `main`, each service call gets the full
budget.

## Designing a system

Before writing a program in which several services or callers change shared
stored data, read `skill/design.md`, which explains which construct suits
each need.

## Topic files

Before writing a program that does one of the following, read its file.

- `skill/services.md`: calls services, handles their failures, or serves
  their methods over HTTP with `rcrun --serve program.ri`, which runs
  `main`, if any.
- `skill/http.md`: serves entity operations over HTTP or maps failures to
  statuses.
- `skill/entities.md`: stores records that outlive one call.
- `skill/queries.md`: reports over, searches, or pages through stored
  records.
- `skill/messaging.md`: hands work to a method without waiting for its
  result.
- `skill/streams.md`: reacts to changes, or runs delayed or recurring work.

## Language capsule

### Program basics

- Files end in `.ri`, comments are `//` and `/* ... */`, and an executable
  has one `main()` with no parameters, result, or error list.
- Newlines end statements, and semicolons separate statements on a line. A
  statement continues onto the next line after a trailing `\`, or inside
  parentheses, square brackets, or the braces of a construction.
- Values and functions start lowercase, one-letter ones too, so `Int N = 1`
  is rejected with `name.unexpected-class`. Types and services start
  uppercase and contain a lowercase letter, as in `@Db`, and constants are
  all uppercase with at least two characters, such as `MAX_N`.
- No variable, parameter, field, function, or method takes a reserved word
  as its name: `and any break case contract continue else embed exhaustive
  false for handle if in is match none not or resume return self true
  unique`.
  The diagnostic is `syntax.unexpected-token` without the word "reserved". A
  local such as `count` hides the built-in function of that name.
- Every variable and constant is declared with its type, as in
  `String DIGITS = "0123"`, not `DIGITS = "0123"`. Module level declares
  constants of any type, such as `[String: Int] RANK`, but no variables
  (`name.unexpected-class`).
- Boolean operators are `and`, `or`, and `not`, which skip the right operand
  when the left decides, as in `i < n and xs[i] > 0`. Precedence, tightest
  first: member access, call, index; unary `-`; `*` `/` `%`; `+` `-`; `??`;
  `<` `<=` `>` `>=`; `==` `!=`; `not`; `and`; `or`; `c ? a : b`. Even inside
  parentheses, a ternary holds no other ternary (`syntax.ternary-nesting`),
  so use `match` or `if`, and no `??` (`syntax.ternary-coalescing-mix`), so
  assign its value to a variable first.
- `print(v)` writes `v` and a line break to standard output, and `log(v)` to
  standard error. A local variable that is not read gets `variable.unread`,
  so a call whose result is not needed stands as a statement, as `f(x)` or
  `$Item[sku: s] else create $Item {}`, and a loop variable or a parameter
  may stay unread.
- `for range(n)` is rejected, so a counted loop is `for _ in range(n)`.
  `for i, x in xs` and `for ch in s` are rejected too, so a loop runs over
  `range(count(xs))` or `split(s, "")`.

### Variables and functions

```ritchie
Int LIMIT = 42

double(Int value) -> Int { return value * 2 }
pair() -> (Int, Bool) { return 1, true }
greet(String name, String greeting = "hello") -> String {
    return f"{greeting} {name}"  // slots hold names, not quotes: see Strings
}

main() {
    Int total = double(LIMIT)
    Int left, right = 1, 2
    Int n, Bool ok = pair()
    String who = greet(name: "ada")
    print(f"{total} {n} {ok} {left + right} {who}")
}
```

A call written as a statement discards its results. A declaration takes
every result, so `Int n = pair()` is rejected with `variable.arity`, and
each variable must be read, except `_`, which may repeat, as in
`Int _, Bool ok = pair()`. `Int at, Bool hit = -1, false` initializes
variables of mixed types, and `a, b = b, a` swaps two. A variable is
assigned on every path before it is read. Arguments are all positional or
all named.

Function types are written `(Int, Int) -> Int`. A closure is written with
`=>` and captures copies of the variables it uses. Each call starts from those
copies, so a closure keeps no state between calls:

```ritchie
apply(Int x, (Int) -> Int f) -> Int { return f(x) }

main() {
    Int offset = 10
    (Int, Int) -> Int plus = (a, b) => a + b
    print(apply(1, x => x + offset) + plus(3, 4))  // 18
}
```

`Name = Type` at module level gives a type a second name, and an array of a
function type needs one, as in `Step = (Int) -> Int` and
`Step[] steps = [x => x + 1]`. Functions go in variables, parameters,
arrays, and dictionaries, not in struct fields.

### Numbers

- `Int` is 64-bit. `Int8`, `Int16`, and `Int32` widen to wider integers.
  Integer `/` truncates toward zero, `%` takes the dividend's sign, and
  division by zero raises `DivisionByZero!`. Overflow wraps at every width
  without an error, but a constant expression must fit its type, so
  `Int16.fromInt(200) * 256` is rejected with `constant.out-of-range`.
  Integers have no bit operators, so `n / 256 % 256` and `n * 256` stand
  in for shifts of a non-negative `n`.
- `abs`, `min`, and `max` are built in. `min` and `max` take two or more
  values of one ordered type, such as strings or dates, so with
  `Int? best = none`, `best = max(best ?? x, x)` keeps a running maximum.
- `Float` is binary64. `print` and an f-string slot write the shortest
  text that reads back as the same value, so `198.0` prints `198` and
  `0.1 + 0.2` prints `0.30000000000000004`, in exponent form from an
  exponent of 6 or below -4, as in `1.5e+07` and `1e-05`.
- `Decimal` is exact decimal arithmetic that keeps the scale of its
  literals, so money needs no integer cents or padding helper:
  `Decimal.fromInt(3) * 2.50` prints `7.50`, and `1.25 * 3.00` gives
  `3.7500`. A literal with a fraction part, such as `0.00`, is a `Decimal`
  where a `Decimal` is required and a `Float` otherwise, so
  `print(1.20 + 3.400)` prints the `Float` `4.6`.
- Integers, Floats, and Decimals do not mix in arithmetic or comparisons,
  so convert with `Float.fromInt(n)`, `Decimal.fromInt(n)`, or
  `Int.fromFloat(x)`, which truncates toward zero.
- A `Byte` holds 0 to 255. `Byte.fromInt(n)` and `Int.fromByte(b)` convert,
  and `Byte[].fromString(s)` and `String.fromBytes(bs)` convert UTF-8.

### Conditions, match, and loops

```ritchie
grade(Int score) -> String {
    match {
        case score >= 90 => return "A"
        any => return "C"
    }
}

main() {
    print(grade(85))
}
```

`if c { } else if d { } else { }` takes no parentheses, and `else` stands on
the line of the closing brace before it. A `match` with a subject, such as
an `Int`, a `String`, or an enum, compares it with each `case` value, and
one without tries each `case` condition, in order. A `case` may list several
values, as in `case "+", "-" => return 1`. The first selected arm runs, and
`any` is the remainder. An arm is one statement, such as
`case 0 => return 1`, or a block in braces. A `match` that lists every enum
member does not count as returning on every path, so when its arms return,
write the last member as `any`.

```ritchie
main() {
    for i in range(3) { print(i) }             // 0, 1, 2
    for i in range(2, 8, 3) { print(i) }       // 2, 5
    for x in [10, 20] { print(x) }
    for k, v in ["a": 1] { print(f"{k}={v}") }
    Int n = 0
    for n < 3 { n += 1 }
    outer: for r in range(3) {
        for c in range(3) {
            if r + c == 3 { break outer }
        }
    }
}
```

`for { }` loops until `break`. `break` and `continue`, also in a `match`
arm, act on the innermost loop, and `break name` or `continue name` act on
the loop labelled `name:`.

### Structs and methods

```ritchie
Point {
    Int x = 0
    Int y = 0
}

Point.shift(Int dx) -> Int {
    self.x += dx
    return self.x
}

Point.at(Int x) -> Point { return Point { x: x } }  // type-level: no self

Tone { PLAIN, BOLD }

Node {
    String name
    Tone tone = Tone.PLAIN
    Node[] kids = []
}

Node.size() -> Int {
    Int n = 1
    for k in self.kids { n += k.size() }
    return n
}

main() {
    Point p = Point.at(1)
    Int x = p.shift(3)
    print(f"{x} {p}")
    Node root = Node { name: "r", tone: Tone.BOLD, kids: [Node { name: "a" }] }
    root.kids[0].kids = append(root.kids[0].kids, Node { name: "b" })
    print(f"{root.tone} {root.size()}")
}
```

This prints `4 Point { x: 4, y: 0 }` and `BOLD 3`. `Point {}` takes every
field default. A default is a constant, so a call there gets
`constant.nonconstant-expression`, and a computed value is supplied at
construction. A method may change `self` and return a value, also on a field
or an element, as in `counters[i].advance()`, and an assignment target may
chain fields and elements, as in `root.kids[0].kids`. A method whose body
does not use `self` is type-level, so `Point.at(1)` is called on its type
and `p.at(1)` is rejected with `call.receiver-kind`. A loop variable is a
copy, so `for p in ps { p.x += 1 }` changes nothing in `ps`: assign
`ps[i].x` in a loop over `range(count(ps))`.

### Arrays

```ritchie
main() {
    Int[] xs = [3, 1, 2]
    xs = append(xs, 4)
    xs[0] = 9
    xs = sort(xs)
    print(xs[1:])            // [2, 4, 9]
    print(xs[:2] == [1, 2])  // true
    Int? at = indexOf(xs, 9)
    print(at ?? -1)          // 3
    [String: Int] d = zip(["a", "b"], [1, 2])
    print(d["b"])
}
```

Array operations are free functions: `count`, `contains`, `indexOf` (an
`Int?`), `first` and `last` (nullable), `append`, `insert(xs, i, v)`,
`removeAt(xs, i)`, `concat`, `reverse`, `sort`, `fill(v, n)`, and `zip`. No
array function changes its argument, so write `xs = sort(xs)` and
`xs = append(xs, v)`. An empty literal `[]` needs a declared type.
`rows[r][c] = 0` assigns one element of an `Int[][]`. `Int[3]` holds exactly
3 elements and is a type apart from `Int[]`, which its slice `k[0:3]` is.
Slices `xs[lo:hi]` are half-open, either bound may be left out, and `==`
compares arrays element by element. Indexing out of range raises
`OutOfRange!`. `map`, `filter`, `reduce`, `sum`, `find`, and `sortBy` do not
exist, and `+` and `+=` do not apply to arrays.

`sort` takes no comparator and rejects structs. Structs have no `==`, so
`contains` and `indexOf` reject them, and a program compares a key field. To
visit structs in the order of a field, group them by that field and sort the
keys:

```ritchie
Entry {
    String name
    Int score
}

main() {
    Entry[] es = [Entry { "a", 3 }, Entry { "b", 1 }, Entry { "c", 3 }]
    [Int: Entry[]] by = [:]
    for e in es { by[e.score] = append(by.get(e.score) ?? [], e) }
    for s in sort(keys(by)) {
        for e in by[s] { print(e.name) }  // b, a, c
    }
}
```

`xs = append(xs, v)` and an element assignment change the value in place,
but a slice and `s = f"{s}..."` copy the whole value, so a loop collects
strings in an array for `join`.

### Strings

A value whose expression holds a string literal, such as `join(xs, " ")` or
`n > 1 ? "s" : ""`, is assigned to a variable first, and the f-string uses
the variable, as `path` in the sample. A `"` inside a slot ends the f-string
(`interpolation.unterminated`).

```ritchie
main() {
    String path = join(reverse(split("usr/local/bin", "/")), " < ")
    print(f"path: {path}")
    String word = "hello"
    Int at = indexOf(word, "l") ?? -1
    print(f"{at} {count(word)} {word[1:3]}")
}
```

- String operations are free functions that take the string first: `count`,
  `isEmpty`, `contains`, `startsWith`, `endsWith`, `indexOf`, `toUpper` and
  `toLower`, which also convert non-ASCII letters, `trim`,
  `replace(s, old, new)`, `split(s, sep)`, and `join(parts, sep)`. `split`
  keeps empty fields, so `split("", " ")` is `[""]`.
  `join(fill("-", n), "")` repeats a string.
- `trim` removes leading and trailing Unicode white space.
- `+` does not join strings, so write `f"{a}{b}"` or use `join`. `"..."`
  and `f"..."` take escapes such as `\n` and `\"`, `{{` writes a brace,
  and a backtick string is raw and may span lines.
- Positions, counts, and order are UTF-8 bytes, so `"Z" < "a"`. `s[i]` is
  rejected, and a slice whose start or end falls inside a character raises
  `InvalidStringBoundary!`: for `String s = "é!"`, `count(s)` is 3, `s[0:1]`
  raises it, and `s[2:3]` is `!`. `split(s, "")` gives the characters.
- `Int.fromString(s)` accepts a sign and digits, so `"075"` gives `75`, and
  raises `Malformed!` for other text, such as `" 5"`.

### Dictionaries and nullable values

```ritchie
main() {
    [String: Int] ages = ["ada": 36]
    String[] f = split("lin 41", " ")
    String who = f[0]
    ages[who] = Int.fromString(f[1])  // not ages[f[0]]
    ages["ada"] = (ages.get("ada") ?? 0) + 1
    print(ages["ada"])
    if has(ages, "lin") { ages = remove(ages, "lin") }
    Int? maybe = ages.get("bo")
    if maybe { print(maybe) }
}
```

The key of a store `d[k] = v` is a variable, its field, a literal, or `+`,
`-`, or `*` of them. Any other key, such as `f[0]`, an f-string, or
`toLower(w)`, gets `assignment.fallible-operand`, so it is assigned to a
variable first, as `who` above. The same holds for an array index in a
store, and a read takes any key.

`[K: V]` is a dictionary and `[:]` is an empty one. `d[k]` raises
`MissingKey!` for a missing key, `d.get(k)` returns `V?`, and `has`, `keys`,
`values`, `remove`, and `count` are free functions. Iteration, `keys`, and
`print(d)` have no fixed order, which can differ between runs, so a program
prints in the order of `sort(keys(d))`. `T?` holds a `T` or `none`. A
program tests it with `if x` or `x != none` before using it as `T`. A test
that leaves the function, such as `if v == none { return -1 }`, narrows `v`
to `T` for the rest of the function, so a later `v ?? 0` is rejected there.

### Errors

```ritchie
Low! { Int n }
High! {}

check(Int n) -> Int {
    if n < 0 { return Low! { n: n } }
    if n > 9 { return High! }
    return n
}

num(String text) -> Int {
    return check(Int.fromString(text)) handle Malformed! => return High!
}

main() {
    Int a = num("-2") handle Low! e => e.n * 10
    Int b = num("x") handle {
        Low! => 0
        High! => 99
    }
    Int c = num("20") handle any => -1
    print(f"{a} {b} {c}")
    for n in [1, 50, 2] {
        print(check(n)) handle High! => break
    }
    print(check(-5))
}
```

Returning an error value raises it, also from `main` or a function without a
result, and a function's result type stays the success type, so `-> Low!` is
rejected with `error.result-position`. An error that no handler catches
passes up through every caller, so a helper raises an error instead of
returning a marker such as `-1`, and its callers need no checks.

A function may list its errors after the result, as in
`-> Int | Low! | High!` or `-> none | Low!`. A list names exactly the
declared errors that can leave the function, callees included
(`contract.undeclared-error`, `contract.unraised-error`). A function that
calls a function value, directly or through other functions, cannot have
one and gets the first code, and a function without one may raise any
error. A function that returns nothing ends with a bare `return` or at its
end, and `return none` is rejected.

Built-in errors, such as `OutOfRange!`, `MissingKey!`, `Malformed!`, and
the remote failures, cannot be declared, listed, or constructed, except
that `rcc --debug` and `rcrun --debug` allow construction.

`handle` follows the whole statement it protects, on the line where that
statement ends, and not an argument inside it. An arm gives the statement's
whole value, as `e.n * 10` gives `a`, or runs `continue`, `break`, `return`,
or `return E!`, and `E! e` declares `e` with the error. An error raised while an
arm runs, also by a call in its `return`, is reported and does not leave the
function, and the original error continues outward. An arm converts the error
it handles into another with `return E!`, as `return High!` converts
`Malformed!` in `num`. `any` and `any e` catch every error, and a block arm
ends with `resume value` to give the value. An arm that only completes, such as
`print("bad")`, cannot recover a statement that stores a field, an element, an
entry, or a receiver (`handle.no-op-store`), so it ends with `continue`, `break`, or `return`, as
in the worked program below. A handler with `handle` on the line of the
closing brace of a block or a loop protects each statement inside, and after
an arm that completes, the block continues with its next statement. A
variable that a protected statement assigns has a value after it, even one
it held before, only when every arm that completes assigns it too.

### Enums and a worked program

```ritchie
Cup { SMALL, LARGE }

Cup.price() -> Decimal {
    match self {
        case Cup.SMALL => return 2.50
        any => return 4.00
    }
}

[String: Cup] CUP_OF = ["S": Cup.SMALL, "L": Cup.LARGE]
Cup[] CUPS = [Cup.SMALL, Cup.LARGE]

Bad! { String why }

Stand {
    [Cup: Int] sold = [:]
    Decimal total = 0.00
}

Stand.apply(String line) -> none | Bad! {
    String[] w = split(line, " ")
    match w[0] {
        case "BUY" => {
            Cup? cup = CUP_OF.get(w[1])
            if cup == none { return Bad! { why: f"no cup {w[1]}" } }
            Int n = Int.fromString(w[2]) handle Malformed! => return Bad! { why: "count" }
            self.sold[cup] = (self.sold.get(cup) ?? 0) + n
            self.total += Decimal.fromInt(n) * cup.price()
        }
        case "LIST" => {
            for c in CUPS { print(f"{c} {self.sold.get(c) ?? 0}") }
            print(self.total)
        }
        any => return Bad! { why: f"unknown command {w[0]}" }
    }
}

main() {
    Stand st = Stand {}
    for line in ["BUY S 3", "BUY L 1", "BUY M 1", "SELL", "LIST"] {
        st.apply(line) handle Bad! e => {
            print(f"error: {e.why}")
            continue
        }
    }
}
```

This prints the two errors, `SMALL 3`, `LARGE 1`, and `11.50`. Enums have no
conversion from text and no member list, so a constant `[String: E]`
converts text through `get`, and a constant `E[]` lists the members. Either
every member of an enum carries a value, as in `Level { LOW: 1, HIGH: 3 }`,
or none does.

### Services

A service is declared as `@Name {}`, and its methods have no `self`, take
defaults and list errors like a function, and are called as
`@Name.method(...)`. Their parameters and results are built-in types,
structs and enums that have a method whose name does not start with `_`,
and arrays and dictionaries of them (`service.boundary-type`).

### Clock, durations, and random numbers

A `Duration` literal is an integer with a unit, `ns`, `us`, `ms`, `s`, `m`,
`h`, or `d`, such as `1500ms`, and `1.5s` is rejected.

`r::Clock.sleep(300ms)` suspends the caller, and `r::Clock.time()` returns
the current `DateTime` and `DateTime.fromUnix(n)` the instant `n` seconds
after the Unix epoch, which prints as `2026-03-02T11:00:00Z`, or with
`t.withOffset(330m)` as `2026-03-02T16:30:00+05:30`. `t + d` adds a
`Duration`, `t - u` gives one, and `n * 1s` makes one. Durations add, and a
`Duration` prints its nonzero parts, so `90m + 45m + 30s` prints `2h15m30s`,
and `0s` prints for zero. Dividing two durations gives a `Float`, so
`Int.fromFloat(d / 1ms)` is the count of milliseconds.

A `Date` is written and printed as `d2026-03-02` and a `Time` of day as
`t23:30:00.5`. Dates and times compare with `<`, `==`, `min`, and `max`. A
`Time` wraps at midnight under `+` and `-` of a `Duration`, and
`t23:30:00.until(t01:00:00)` is `1h30m`. A `Date` has `addDays(n)`,
`addYears(n)`, `daysUntil(other)`, an `Int`, and `addMonths(n)`, which gives
`d2026-02-28` for `d2026-01-31.addMonths(1)`. The minutes since midnight of
a `Time t` are `Int.fromFloat((t - t00:00:00) / 1m)`, and
`t00:00:00 + m * 1m` gives the `Time` back.

`r::Random.seed(s)` with a `Byte[32] s` repeats its draws, `r::Random.new()`
does not, and `g.range(lo, hi)` draws an `Int` in `[lo, hi)`. A generator
is copied like any value, so a helper that draws returns it, and a closure
that captures a generator draws the same numbers at every call.

### Remote failures

The runtime can fail a service call with `Unavailable!`, `Rejected!`,
`Conflict!`, `Unmodified!`, or `Cancelled!`, which mean that the call
changed nothing, or `Unverified!`, which means that a write may have
happened. A call that exceeds its time budget fails with one of the last
three.

### Futures

A call of a service method that cannot write stored state does not hold up
the statements after it. It is sent when the program reaches it, or earlier
in the loops below, and the program waits for its result at the first use of
the value. A call whose method can write, directly or through the calls it
makes, and every entity call first wait for every earlier call and then
finish at their statement, so writes take effect in written order without a
data dependency or a sleep between them. A routine returns only after every
call it made has finished.

- Storing a result in a variable or an array element, or appending it to an
  array, does not wait when the target has the result's type, but a `T?`
  target for a `T` result waits. `count(xs)` of an array of results does
  not wait either. Every other use waits, such as a dictionary entry, a
  field, arithmetic, `if`, an argument of another call, and `print`.
- `print`, `r::Clock.sleep`, and a call of a function value wait for every
  call sent so far. Inside a service method they do not order the calls of
  its caller. `log` does not wait, so a routine can write diagnostics with it.
- A `for ... in` loop whose body holds none of those three sends the calls
  of all its iterations together. This applies to a call whose arguments are
  the loop variable, literals, and variables that the loop does not assign.
  A call that takes a result as an argument is sent when its iteration
  reaches it, so such calls run in sequence across iterations.
- Dependent calls for one item go in a local routine, which starts like a
  service call when it holds no `print`, sleep, call of a function value,
  closure, assignment to a parameter, `for` loop without `in`, or
  recursion, so calling it for every item runs the items together.
- A call's failure is raised at the call's statement, and only a handler
  there catches it, so an arm on a later use gets `handle.dead-arm`.
- A handler whose arms each give or return a literal, a constant, or a
  variable, as in `handle Low! => 0`, does not wait. Any other arm that can
  catch a failure of the call, such as an f-string, makes the call wait.
- Leaving a routine cancels the calls written after the exit, and
  `continue` and `break` cancel the calls sent ahead for the statements they
  skip, though a cancelled call may already have run.

```ritchie
@Gauge {}
@Gauge.level(Int id) -> Int { r::Clock.sleep(50ms); return id }
@Gauge.trend(Int lv) -> Int { r::Clock.sleep(50ms); return lv * 2 }

reading(Int id) -> Int {
    Int lv = @Gauge.level(id)
    return lv + @Gauge.trend(lv)
}

main() {
    Int total = 0
    for id in [1, 2, 3] { total += reading(id) }  // the items overlap
    print(total)
}
```

### Projects and modules

A project is a directory with `NAME.ritchie.toml`, whose `[modules]` table
maps each module to its directory. Every `.ri` file under that directory
belongs to the module, and one module declares `main`. This project has
the files `demo.ritchie.toml`, `main.ri`, and `geo/geo.ri`:

```toml
[modules]
app = "."      # main.ri and input.ri sit beside this file
geo = "geo"
```

The module at `"."` takes every file beside the `.toml` file and in each
subfolder that no other module claims. With `app = "app"`, `main.ri`
and `input.ri` both go in `app/`.

```ritchie
// geo/geo.ri
Color { RED, BLUE }

Color.red() -> Color { return Color.RED }

Box { Int side }

Box.of(Int side) -> Box { return Box { side: side } }
Box.area() -> Int { return self.side * self.side }
```

```ritchie
// main.ri
main() {
    geo::Box b = geo::Box.of(3)
    geo::Color c = geo::Color.red()
    print(f"{b.area()} {c}")  // 9 RED
}
```

`rcrun` with no file, run in the project directory, runs the project, and
`rcc` with no file writes `demo`, or `demo.run` when a service is declared.
`::` reaches another module, as in `geo::Box.of(3)`, `stock::Missing! e`,
and `stock::@Depot.level("pen")`, and a bare `@Depot` there gets
`type.unknown`. Only a type with a method whose name does not start with
`_`, those methods, an error type and its fields, and a service cross
modules. Fields, struct literals, enum members, free functions, and
constants are rejected in another module with `module.unpublished-member`,
so the declaring module provides type-level methods such as `Box.of` and
`Color.red`, and another module reads a struct, such as one a service
returns, through its methods, as `b.area()`. A method cannot share a field's
name (`member.duplicate-declaration`), so a getter of the field `side` takes
another name, such as `length()`. Another module cannot construct the error
either, so it raises its own, as in
`lib::Gate.check(n) handle lib::Refused! e => return Large! { why: e.why }`.
