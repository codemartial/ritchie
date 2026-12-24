package lower

import (
	"strings"
	"testing"

	"ritchie.dev/internal/check"
	"ritchie.dev/internal/diagnostics"
	"ritchie.dev/internal/syntax"
	"ritchie.dev/internal/testsrc"
)

// lowered parses, checks, and lowers a source set and returns the kernel files with the diagnostics of any stage.
func lowered(files []testsrc.File) ([]*syntax.File, []diagnostics.Record, error) {
	return loweredUnder(files, check.Options{}, false)
}

// loweredUnder lowers a source set under checker options and the schedule of a build.
func loweredUnder(files []testsrc.File, opts check.Options, sequential bool) ([]*syntax.File, []diagnostics.Record, error) {
	trees, diags := testsrc.Parse(files)
	if len(diags) > 0 {
		return nil, diags, nil
	}
	p, diags, err := check.Check(trees, opts)
	if err != nil || len(diags) > 0 {
		return nil, diags, err
	}
	if diags := Run(p, false).Limits; len(diags) > 0 {
		return nil, diags, nil
	}
	k, diags, err := Lower(p, sequential)
	if err != nil || len(diags) > 0 {
		return nil, diags, err
	}
	return k.Files, nil, nil
}

func TestIntegralDecimalLowersToLiteral(t *testing.T) {
	src := []testsrc.File{{Path: "case.ri", Text: "Decimal FIVE = Decimal.fromInt(5)\nmain() {\n    Decimal d = FIVE\n    log(d)\n}\n"}}
	got, diags, err := lowered(src)
	if err != nil || len(diags) > 0 {
		t.Fatalf("lowering: %v %s", err, testsrc.Describe(diags))
	}
	text := syntax.Print(got[0])
	if !strings.Contains(text, "Decimal d = 5e0\n") {
		t.Errorf("the constant is not written in exponent form:\n%s", text)
	}
	if _, diags, err := lowered([]testsrc.File{{Path: "case.ri", Text: text}}); err != nil || len(diags) > 0 {
		t.Errorf("the printed kernel program does not check: %v %s", err, testsrc.Describe(diags))
	}
}

var readCases = []struct {
	name    string
	program string
	want    string
}{
	{"a field before an argument whose rewrite hoists statements", `Bag {
    Int[] items
}

size(Int[] xs, Int k) -> Int {
    return count(xs) + k
}

main() {
    Bag b = Bag { items: [1, 2, 3] }
    Bool wide = count(b.items) > 2
    print(size(b.items, wide ? 1 : 2))
}
`, `Bag {
    Int[] items
}

size(Int[] xs, Int k) -> Int {
    return count(xs) + k
}

main() {
    Bag b = Bag { items: [1, 2, 3] }
    Bool wide = count(b.items) > 2
    Int t
    match {
        case wide => { t = 1 }
        any => { t = 2 }
    }
    print(size(b.items, t))
}
`},
	{"a field written as an argument by name after a call of an earlier parameter", `Bag {
    Int[] items
}

size(Int[] xs, Int k) -> Int {
    return count(xs) + k
}

next(Int k) -> Int {
    return k + 1
}

main() {
    Bag b = Bag { items: [1, 2, 3] }
    print(size(k: next(2), xs: b.items))
}
`, `Bag {
    Int[] items
}

size(Int[] xs, Int k) -> Int {
    return count(xs) + k
}

next(Int k) -> Int {
    return k + 1
}

main() {
    Bag b = Bag { items: [1, 2, 3] }
    Int t = next(2)
    print(size(b.items, t))
}
`},
}

func TestUnchangedOperandReadWhereUsed(t *testing.T) {
	for _, c := range readCases {
		got, diags, err := lowered([]testsrc.File{{Path: "case.ri", Text: c.program}})
		if err != nil || len(diags) > 0 {
			t.Errorf("%s: lowering: %v %s", c.name, err, testsrc.Describe(diags))
			continue
		}
		if text := syntax.Print(got[0]); text != c.want {
			t.Errorf("%s: the kernel text is\n%s\nwant\n%s", c.name, text, c.want)
		}
	}
}

var constantCases = []struct {
	name    string
	program string
	want    string
}{
	{"a module constant whose value is a collection, read by one element", `Int[] SQUARES = [0, 1, 4, 9, 16, 25, 36, 49, 64, 81]

square(Int n) -> Int {
    return SQUARES[n]
}

main() {
    print(square(7))
}
`, `Int[] SQUARES = [0, 1, 4, 9, 16, 25, 36, 49, 64, 81]

square(Int n) -> Int {
    return SQUARES[n]
}

main() {
    print(square(7))
}
`},
	{"a constant call whose result is a collection, and the count of one", `main() {
    Int[] a = fill(0, 4000000)
    print(count(a))
    print(count(fill(0, 4000000)))
}
`, `main() {
    Int[] a = fill(0, 4000000)
    print(count(a))
    print(4000000)
}
`},
	{"a constant built from another, a scalar constant, and a local constant", `Int[] TABLE = [1, 2, 3]
Int[] DOUBLED = concat(TABLE, TABLE)
Int LIMIT = count(DOUBLED)

main() {
    print(LIMIT)
    print(TABLE[0])
    Int[] LOCAL = [5, 6]
    Int[] ys = append(LOCAL, LIMIT)
    print(ys)
}
`, `Int[] TABLE = [1, 2, 3]

Int[] DOUBLED = concat(TABLE, TABLE)

main() {
    print(6)
    print(1)
    Int[] LOCAL = [5, 6]
    Int[] ys = append(LOCAL, 6)
    print(ys)
}
`},
	{"a method that can change its receiver on an element of a constant", `Tile {
    Int w
}

Tile.grow() {
    self.w = self.w + 1
}

Tile[] TILES = [Tile { w: 1 }, Tile { w: 2 }]

main() {
    Int i = 1
    TILES[i].grow()
    print(TILES[i].w)
}
`, `Tile {
    Int w
}

Tile.grow() {
    self.w = self.w + 1
}

Tile[] TILES = [Tile { w: 1 }, Tile { w: 2 }]

main() {
    Int i = 1
    Tile t = TILES[i]
    t.grow()
    print(TILES[i].w)
}
`},
	{"a nullable constant whose value is a collection as the left operand of ??", `Int[]? MAYBE = [1, 2]

main() {
    Int[] xs = MAYBE ?? [0]
    print(xs)
}
`, `Int[]? MAYBE = [1, 2]

main() {
    Int[]? t = MAYBE
    Int[] xs
    match {
        case t != none => { xs = t }
        any => { xs = [0] }
    }
    print(xs)
}
`},
	{"a constant whose initializer needs a statement in front of it", `Int[]? MAYBE = [1, 2]
Decimal HALF = 0.5
Int[] PICKED = MAYBE ?? [0]

main() {
    Decimal[] RATES = reverse([HALF * 2.0, HALF])
    print(RATES)
    print(PICKED)
}
`, `Int[]? MAYBE = [1, 2]

Int[] PICKED = [1, 2]

main() {
    Decimal[] RATES = [0.5, 1.00]
    print(RATES)
    print(PICKED)
}
`},
	{"a constant array of references to functions, which each use builds", `Step = (Int) -> Int

double(Int x) -> Int {
    return x * 2
}

Step[] STEPS = [double]

main() {
    Int v = 1
    for step in STEPS {
        v = step(v)
    }
    print(v)
}
`, `double(Int x) -> Int {
    return x * 2
}

main() {
    Int v = 1
    for step in [double] {
        v = step(v)
    }
    print(v)
}
`},
}

func TestCollectionConstantStaysDeclaration(t *testing.T) {
	for _, c := range constantCases {
		got, diags, err := lowered([]testsrc.File{{Path: "case.ri", Text: c.program}})
		if err != nil || len(diags) > 0 {
			t.Errorf("%s: lowering: %v %s", c.name, err, testsrc.Describe(diags))
			continue
		}
		text := syntax.Print(got[0])
		if text != c.want {
			t.Errorf("%s: the kernel text is\n%s\nwant\n%s", c.name, text, c.want)
		}
		again, diags, err := lowered([]testsrc.File{{Path: "case.ri", Text: text}})
		if err != nil || len(diags) > 0 {
			t.Errorf("%s: lowering the kernel text: %v %s", c.name, err, testsrc.Describe(diags))
			continue
		}
		if text := syntax.Print(again[0]); text != c.want {
			t.Errorf("%s: the kernel text lowers to\n%s\nwant itself", c.name, text)
		}
	}
}

const gaugeService = `@Gauge {}

@Gauge.level(Int id) -> Int {
    return id
}

@Gauge.list(Int id) -> Int[] {
    return [id]
}

@Gauge.note(Int id) {
    log(id)
}

`

const ledgerService = `$Entry {
    Int v
}

@Ledger {}

@Ledger.record(Int v) {
    create $Entry { v: v }
}

`

// futureCase is a program with remote reads.
type futureCase struct {
	name, program string
	sequential    bool
	want          string
}

var futureCases = []futureCase{
	{"a local of a nullable type that holds a future takes a value of the underlying type", `@Index {}

@Index.find(Int id) -> Int? {
    return id
}

main() {
    Int? p = 2
    p = @Index.find(1)
    print(p ?? 0)
}
`, false, `main() {
    future<Int?> p = 2
    p = send @Index.find(1)
    Int r
    match {
        case wait p != none => { r = wait p }
        any => { r = 0 }
    }
    join
    print(r)
}
`},
	{"a read is a send whose future a local holds, and a join stands before the output that the sends reach", gaugeService + `main() {
    Int a = @Gauge.level(1)
    Int b = @Gauge.level(2)
    print(a + b)
}
`, false, `main() {
    future<Int> a = send @Gauge.level(1)
    future<Int> b = send @Gauge.level(2)
    join
    print(wait a + wait b)
}
`},
	{"a use between two reads waits before the second read is sent", gaugeService + `main() {
    Int a = @Gauge.level(1)
    Int c = a + 0
    Int b = @Gauge.level(2)
    print(c + b)
}
`, false, `main() {
    future<Int> a = send @Gauge.level(1)
    Int c = wait a + 0
    future<Int> b = send @Gauge.level(2)
    join
    print(c + wait b)
}
`},
	{"a handler that supplies or returns known values is the arms of its send, and a handler that runs code waits for its read at the statement", gaugeService + `main() {
    Int misses = 0
    Int a = @Gauge.level(2) handle Unavailable! => 0
    Int b = @Gauge.level(1) handle any => { return }
    Int c = @Gauge.level(2) handle any => {
        misses += 1
        resume 0
    }
    @Gauge.note(3) handle any => {}
    print(a + b + c + misses)
}
`, false, `main() {
    Int misses = 0
    future<Int> a = send @Gauge.level(2) {
        case Unavailable! => 0
    }
    future<Int> b = send @Gauge.level(1) {
        any! => return
    }
    Int c
    match wait send @Gauge.level(2) {
        case Int v => { c = v }
        any! => {
            misses = misses + 1
            c = 0
        }
    }
    send @Gauge.note(3) {
        any! => {}
    }
    join
    print(wait a + wait b + c + misses)
}
`},
	{"a constant of a struct type, an enum member, and a constant of an enum type are known values", gaugeService + `Level { Int value }
Fate { KEEP, SKIP }
Level EMPTY = Level { value: 0 }
Fate OFF = Fate.SKIP
level() -> Level {
    Int a = @Gauge.level(1) handle Unavailable! => return EMPTY
    return Level { value: a }
}
fate() -> Fate {
    Int a = @Gauge.level(1) handle {
        Unavailable! => return OFF
        any => return Fate.KEEP
    }
    if a > 0 { return Fate.KEEP }
    return Fate.SKIP
}
main() {
    print(level().value)
    print(fate() == OFF)
}
`, false, `level() -> Level {
    future<Int> a = send @Gauge.level(1) {
        case Unavailable! => return Level { value: 0 }
    }
    join
    return Level { value: wait a }
}

fate() -> Fate {
    future<Int> a = send @Gauge.level(1) {
        case Unavailable! => return Fate.SKIP
        any! => return Fate.KEEP
    }
    match {
        case wait a > 0 => {
            join
            return Fate.KEEP
        }
    }
    join
    return Fate.SKIP
}

main() {
    print(level().value)
    print(fate() == Fate.SKIP)
}
`},
	{"a handler on a block or on a loop whose arms supply or return known values is the arms of the send of each statement that it protects, and one with an arm that runs code waits for each read at its statement", gaugeService + `main() {
    Int a = 9
    {
        a = @Gauge.level(1)
        Int b = @Gauge.level(2)
        a = a + b
    } handle Unavailable! => 0
    for id in [3, 4] {
        Int c = @Gauge.level(id)
        a = a + c
    } handle any => { return }
    {
        Int d = @Gauge.level(5)
        a = a + d
    } handle any => {
        a = a + 1
        resume 0
    }
    print(a)
}
`, false, `main() {
    future<Int> a = 9
    {
        a = send @Gauge.level(1) {
            case Unavailable! => 0
        }
        future<Int> b = send @Gauge.level(2) {
            case Unavailable! => 0
        }
        a = wait a + wait b
    }
    for id in [3, 4] {
        future<Int> c = send @Gauge.level(id) {
            any! => return
        }
        a = wait a + wait c
    }
    {
        Int d
        match wait send @Gauge.level(5) {
            case Int v => { d = v }
            any! => {
                a = wait a + 1
                d = 0
            }
        }
        a = wait a + d
    }
    join
    print(wait a)
}
`},
	{"the arms of the enclosing handlers that can select a failure of a read are the arms of its send when each supplies known values to the statement of the read or returns known values, and an arm that selects no failure of the read does not make it wait", gaugeService + `main() {
    Int a = 9
    Int d = 0
    {
        a = @Gauge.level(1) handle Unavailable! => 0
        Int b = @Gauge.level(2) handle Unavailable! => 0
        a = a + b
    } handle Cancelled! => 5
    {
        if a > 0 {
            Int c = @Gauge.level(3)
            a = a + c
        }
    } handle any => { return }
    {
        Int e = @Gauge.level(4)
        a = a + e / d
    } handle {
        Unavailable! => 0
        DivisionByZero! => {
            d = 1
            resume a
        }
    }
    print(a)
}
`, false, `main() {
    future<Int> a = 9
    Int d = 0
    {
        a = send @Gauge.level(1) {
            case Unavailable! => 0
            case Cancelled! => 5
        }
        future<Int> b = send @Gauge.level(2) {
            case Unavailable! => 0
            case Cancelled! => 5
        }
        a = wait a + wait b
    }
    {
        match {
            case wait a > 0 => {
                future<Int> c = send @Gauge.level(3) {
                    any! => return
                }
                a = wait a + wait c
            }
        }
    }
    {
        future<Int> e = send @Gauge.level(4) {
            case Unavailable! => 0
        }
        match wait e / d {
            case Int v => { a = wait a + v }
            case DivisionByZero! e1 => {
                d = 1
                a = wait a
            }
        }
    }
    join
    print(wait a)
}
`},
	{"a store of an element, an append, a collection literal, and a loop over a collection of futures move, count uses no future, and a read whose type the store changes waits", gaugeService + `main() {
    Int[] xs = [@Gauge.level(1), 2]
    xs = append(xs, @Gauge.level(3))
    xs[0] = @Gauge.level(4)
    Int second = xs[1]
    Int n = count(xs)
    Int sum = 0
    for x in xs {
        sum += x
    }
    Int[] whole = @Gauge.list(6)
    Int? maybe = @Gauge.level(7)
    print(sum + n + second + count(whole))
    print(maybe)
    print(xs)
}
`, false, `main() {
    future<Int>[] xs = [send @Gauge.level(1), 2]
    xs = append(xs, send @Gauge.level(3))
    xs[0] = send @Gauge.level(4)
    future<Int> second = xs[1]
    Int n = count(xs)
    Int sum = 0
    for x in xs {
        sum = sum + wait x
    }
    future<Int[]> whole = send @Gauge.list(6)
    Int? maybe = wait send @Gauge.level(7)
    join
    print(sum + n + wait second + count(wait whole))
    print(maybe)
    print(wait xs)
}
`},
	{"two reads among the operands of one operation are both sent before the operation waits for the first", gaugeService + `main() {
    Int v = @Gauge.level(1) + @Gauge.level(2)
    print(v)
}
`, false, `main() {
    future<Int> t = send @Gauge.level(1)
    future<Int> t1 = send @Gauge.level(2)
    Int v = wait t + wait t1
    join
    print(v)
}
`},
	{"the values of a dictionary hold futures and its keys hold none", gaugeService + `main() {
    [Int: Int] d = [1: @Gauge.level(1)]
    Int key = @Gauge.level(2)
    d[key] = @Gauge.level(3)
    Int sum = 0
    for k, v in d {
        sum += k + v
    }
    print(sum + count(d) + d[1])
}
`, false, `main() {
    [Int: future<Int>] d = [1: send @Gauge.level(1)]
    future<Int> key = send @Gauge.level(2)
    d[wait key] = send @Gauge.level(3)
    Int sum = 0
    for k, v in d {
        Int t = k + wait v
        sum = sum + t
    }
    join
    print(sum + count(d) + wait d[1])
}
`},
	{"a call of log is no effect, so the routine does not wait before it", gaugeService + `main() {
    Int a = @Gauge.level(1)
    log("sent")
    print(a)
}
`, false, `main() {
    future<Int> a = send @Gauge.level(1)
    log("sent")
    join
    print(wait a)
}
`},
	{"a wait on the clock is an effect, so a join stands before it", gaugeService + `main() {
    Int a = @Gauge.level(1)
    r::Clock.sleep(10ms)
    print(a)
}
`, false, `main() {
    future<Int> a = send @Gauge.level(1)
    join
    r::Clock.sleep(10ms)
    print(wait a)
}
`},
	{"a call of a reader is a send, and one whose result the next statement computes on is waited for at its statement", gaugeService + `reading(Int id) -> Int {
    return @Gauge.level(id)
}

main() {
    Int r = reading(1)
    Int s = reading(2)
    Int t = s + 1
    print(r + t + reading(3))
}
`, false, `reading(Int id) -> Int {
    return wait send @Gauge.level(id)
}

main() {
    future<Int> r = send reading(1)
    Int s = wait send reading(2)
    Int t = s + 1
    join
    print(wait r + t + reading(3))
}
`},
	{"a local that a closure reads holds no future, and the body of a closure holds its own", gaugeService + `main() {
    Int base = @Gauge.level(1)
    (Int) -> Int add = (Int n) => {
        Int a = @Gauge.level(n)
        Int b = @Gauge.level(base)
        return a + b
    }
    print(add(2))
}
`, false, `main() {
    Int base = wait send @Gauge.level(1)
    (Int) -> Int add = (Int n) => {
        future<Int> a = send @Gauge.level(n)
        future<Int> b = send @Gauge.level(base)
        join
        return wait a + wait b
    }
    join
    print(add(2))
}
`},
	{"a future of a nullable value is waited for at its presence test and at each narrowed use", `@Index {}

@Index.find(Int id) -> Int? {
    return id
}

main() {
    Int? a = @Index.find(1)
    if a != none {
        print(a + 1)
    }
}
`, false, `main() {
    future<Int?> a = send @Index.find(1)
    match {
        case wait a != none => {
            join
            print(wait a + 1)
        }
    }
    join
}
`},
	{"a mutation keeps its call and a join stands before it", gaugeService + ledgerService + `main() {
    Int a = @Gauge.level(1)
    @Ledger.record(a)
    @Ledger.record(2)
}
`, false, `main() {
    future<Int> a = send @Gauge.level(1)
    join
    @Ledger.record(wait a)
    @Ledger.record(2)
}
`},
	{"a send whose call is a mutation lowers to the call", gaugeService + ledgerService + `main() {
    future<Int> a = send @Gauge.level(1)
    send @Ledger.record(2)
    join
    print(wait a)
}
`, false, `main() {
    future<Int> a = send @Gauge.level(1)
    join
    @Ledger.record(2)
    join
    print(wait a)
}
`},
	{"the sequential schedule waits for every read at its place", gaugeService + `main() {
    Int a = @Gauge.level(1)
    Int b = @Gauge.level(2)
    @Gauge.note(3)
    print(a + b)
}
`, true, `main() {
    Int a = wait send @Gauge.level(1)
    Int b = wait send @Gauge.level(2)
    wait send @Gauge.note(3)
    join
    print(a + b)
}
`},
}

func TestFuturesRulesWriteKernelForms(t *testing.T) {
	for _, c := range futureCases {
		opts := check.Options{}
		got, diags, err := loweredUnder([]testsrc.File{{Path: "case.ri", Text: c.program}}, opts, c.sequential)
		if err != nil || len(diags) > 0 {
			t.Errorf("%s: lowering: %v %s", c.name, err, testsrc.Describe(diags))
			continue
		}
		text := syntax.Print(got[0])
		if !strings.HasSuffix(text, "\n\n"+c.want) {
			t.Errorf("%s: the kernel text is\n%s\nwant its routines from main to be\n%s", c.name, text, c.want)
			continue
		}
		again, diags, err := loweredUnder([]testsrc.File{{Path: "case.ri", Text: text}}, opts, c.sequential)
		if err != nil || len(diags) > 0 {
			t.Errorf("%s: lowering the kernel text: %v %s", c.name, err, testsrc.Describe(diags))
			continue
		}
		if twice := syntax.Print(again[0]); twice != text {
			t.Errorf("%s: the kernel text lowers to\n%s\nwant itself", c.name, twice)
		}
	}
}

func TestEntityFormsPassThrough(t *testing.T) {
	src := []testsrc.File{{Path: "case.ri", Text: `Number = Int
Int START = 5

$Account {
    unique String name
    Number balance = START
}

$Account.deposit(Int n) {
    self.balance += n
}

$Account.total() -> Int {
    return self.balance
}

label() -> String {
    return "ab"
}

main() {
    $Account a = create $Account { name: label(), balance: 1 }
    a.deposit(2)
    $Account b = $Account[name: "ab"]
    print(b.total())
    $Account c = $Account[name: "zz"] handle {
        NotFound! => return
    }
    print(c.total())
}
`}}
	want := `$Account {
    unique String name
    Int balance = 5
}

$Account.deposit(Int n) {
    self.balance = self.balance + n
}

$Account.total() -> Int {
    return self.balance
}

label() -> String {
    return "ab"
}

main() {
    $Account a = create $Account { name: label(), balance: 1 }
    a.deposit(2)
    $Account b = $Account[name: "ab"]
    print(b.total())
    $Account c
    match $Account[name: "zz"] {
        case $Account v => { c = v }
        case NotFound! e => { return }
    }
    print(c.total())
}
`
	got, diags, err := lowered(src)
	if err != nil || len(diags) > 0 {
		t.Fatalf("lowering: %v %s", err, testsrc.Describe(diags))
	}
	text := syntax.Print(got[0])
	if text != want {
		t.Errorf("kernel program:\n%s\nwant:\n%s", text, want)
	}
	again, diags, err := lowered([]testsrc.File{{Path: "case.ri", Text: text}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("the printed kernel program does not lower: %v %s", err, testsrc.Describe(diags))
	}
	if syntax.Print(again[0]) != text {
		t.Errorf("the lowering changes the kernel program:\n%s", syntax.Print(again[0]))
	}
}

func TestViewQueryDeclsPassThrough(t *testing.T) {
	text := `$Account {
    Int balance
}

%Row {
    Int b
}

%rich(Int n) -> %Row {
    from $Account a
    where a.balance > n
    select {
        b: a.balance
    }
}

main() {
    print(1)
}
`
	got, diags, err := lowered([]testsrc.File{{Path: "case.ri", Text: text}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("lowering: %v %s", err, testsrc.Describe(diags))
	}
	if printed := syntax.Print(got[0]); printed != text {
		t.Errorf("kernel program:\n%s\nwant:\n%s", printed, text)
	}
}

func TestStreamFormsPassThrough(t *testing.T) {
	src := []testsrc.File{{Path: "case.ri", Text: `Orders~> {
    Placed { $Order# #order, Int number }
    Paid { $Order# #order, Int amount = 0 }
}

$Order {
    unique Int number
    Int paid = 0
}

$Order.pay(Int amount) {
    self.paid += amount
    Orders~>Paid { order: self.id, amount: amount + 1 }
    Orders~>Paid { order: self.id, amount: amount + 2 } after 1h
    Orders~>Paid.cancel(self.id)
}

@Shop {}

@Shop.place(Int number, Duration wait) {
    $Order o = $Order[number: number] else create $Order {}
    Orders~>Placed { order: o.id, number: number * 2 }
    Orders~>Placed held = Orders~>Placed { order: o.id, number: number }
    Orders~> held every wait
    Orders~>Placed.cancel(o.id)
    o->pay(number + 1)
    @Shop->note(number + 2)
    Orders~>.rewind(@Shop.placed)
    print(Orders~>.lag(@Shop.every) + $Order~>.lag(@Shop.changed))
}

@Shop.note(Int n) {}

@Shop.placed(Placed e) <~ Orders {
    print(e.number)
}

@Shop.every(e) <~ Orders {
    match e {
        case Placed p => print(p.number)
        case Orders~>Paid p => print(p.amount)
    }
}

@Shop.changed(e) <~ $Order~> {
    print(e.state.paid + e.version)
}

main() {
    @Shop.place(1, 1h)
}
`}}
	want := `Orders~> {
    Placed {
        $Order# #order
        Int number
    }
    Paid {
        $Order# #order
        Int amount
    }
}

$Order {
    unique Int number
    Int paid = 0
}

$Order.pay(Int amount) {
    self.paid = self.paid + amount
    Orders~>Paid { order: self.id, amount: amount + 1 }
    Orders~>Paid { order: self.id, amount: amount + 2 } after 1h
    Orders~>Paid.cancel(self.id)
}

@Shop {}

@Shop.place(Int number, Duration wait) {
    $Order o = $Order[number: number] else create $Order {}
    Orders~>Placed { order: o.id, number: number * 2 }
    Orders~>Placed held = Orders~>Placed { order: o.id, number: number }
    Orders~> held every wait
    Orders~>Placed.cancel(o.id)
    o->pay(number + 1)
    @Shop->note(number + 2)
    Orders~>.rewind(@Shop.placed)
    print(Orders~>.lag(@Shop.every) + $Order~>.lag(@Shop.changed))
}

@Shop.note(Int n) {}

@Shop.placed(Placed e) <~ Orders {
    print(e.number)
}

@Shop.every(e) <~ Orders {
    match e {
        case Orders~>Placed p => { print(p.number) }
        case Orders~>Paid p => { print(p.amount) }
    }
}

@Shop.changed(e) <~ $Order~> {
    print(e.state.paid + e.version)
}

main() {
    @Shop.place(1, 1h)
}
`
	got, diags, err := lowered(src)
	if err != nil || len(diags) > 0 {
		t.Fatalf("lowering: %v %s", err, testsrc.Describe(diags))
	}
	text := syntax.Print(got[0])
	if text != want {
		t.Errorf("kernel program:\n%s\nwant:\n%s", text, want)
	}
	again, diags, err := lowered([]testsrc.File{{Path: "case.ri", Text: text}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("the printed kernel program does not lower: %v %s", err, testsrc.Describe(diags))
	}
	if syntax.Print(again[0]) != text {
		t.Errorf("the lowering changes the kernel program:\n%s", syntax.Print(again[0]))
	}
}
