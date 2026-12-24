// This file tests the rules of views, of the clauses of a query, and of a query call.
package check

import (
	"strings"
	"testing"

	"ritchie.dev/internal/syntax"
	"ritchie.dev/internal/testsrc"
)

const shop = `Cents := Int
Int MAX = 3
Int ZERO = 0
Channel { WEB, SHOP }
$Customer { unique String name, String city }
$Order { unique Int number, $Customer customer, Decimal total, Cents fee, Float rate, Date placedOn, Duration wait, Bool filled, Int? score, Channel channel }
%Line {
    from   $Order o
    select { number: o.number, buyer: o.customer.id, total: o.total, withTax: o.total * 1.25 }
}
%Name { String name }
%Sum { String name, Int orders, Decimal revenue, Cents fees }
`

func TestAQueryTypesEveryOperandOfItsClauses(t *testing.T) {
	rows := []row{
		{"a query without a select clause returns the rows of its entity", one(shop + "%open(Decimal floor) -> %Order {\n    from  $Order o\n    where o.filled == true and o.total > floor\n    sort  o.total desc\n    limit MAX\n}\n"), nil},
		{"a query method on the implicit view of an entity returns its rows", one(shop + "%Order.inCities(Int[] numbers) {\n    from  $Order o\n    where o.number in numbers and not o.filled == true\n}\n"), nil},
		{"a comparison takes a parameter, a constant, a literal, and an enum member", one(shop + "%pick(Date since) -> %Order {\n    from  $Order o\n    where o.placedOn >= since and o.number < MAX and o.channel == Channel.WEB and o.total > 1.50 and o.number > -3\n}\n"), nil},
		{"a chain compares a field with two bounds", one(shop + "%between(Int first, Int last) -> %Order {\n    from  $Order o\n    where first <= o.number <= last\n}\n"), nil},
		{"a distinct numeric type is an operand of arithmetic and of sum", one(shop + "%fees(Cents floor) -> %Sum {\n    from   $Customer c, $Order o\n    where  o.customer == c and o.fee + o.fee > floor\n    group  by c\n    select { name: c.name, orders: count(o), revenue: sum(o.total), fees: sum(o.fee) }\n    having revenue > 0.00\n    sort   revenue desc\n}\n"), nil},
		{"a query reads a view with a source and its computed column", one(shop + "%Line.over(Decimal floor) {\n    from  %Line l\n    where l.withTax > floor\n    sort  l.withTax desc\n}\n"), nil},
		{"count takes a source variable over a view with a source", one(shop + "%Tally { Int orders }\n%tally() -> %Tally {\n    from   %Line l\n    select { orders: count(l) }\n}\n"), nil},
		{"an optional source, a test for a row, and the String tests are typed", one(shop + "%idle(String part) -> %Name {\n    from   $Customer c, $Order? o\n    where  o.customer == c and o == none and contains(toLower(c.name), toLower(part)) and not exists($Order p where p.customer == c and p.filled == true)\n    select distinct { name: c.name }\n    sort   name\n}\n"), nil},
		{"a Duration field takes an ordering comparison and a negative literal", one(shop + "%slow(Duration d) -> %Order {\n    from  $Order o\n    where o.wait > -5s and o.wait < d\n    sort  o.wait desc\n}\n"), nil},
		{"an integer field compares with a variable of another integer type", one(shop + "$Box { Int32 parts }\n%having(Int parts, Int[] many, Int8 few) -> %Box {\n    from  $Box b\n    where b.parts == parts and b.parts in many and b.parts > few\n}\n"), nil},
		{"an integer field does not compare with a variable of another kind", one(shop + "$Box { Int32 parts }\n%bad(String parts) -> %Box {\n    from  $Box b\n    where b.parts == parts\n}\n"), []string{"type.mismatch"}},
		{"arithmetic over a nullable field does not fill a column that is not nullable", one(shop + "%Score { Int score }\n%bad() -> %Score {\n    from   $Order o\n    select { score: o.score + 1 }\n}\n"), []string{"type.mismatch"}},
		{"arithmetic over a nullable field fills a nullable column", one(shop + "%Score { Int? score }\n%next() -> %Score {\n    from   $Order o\n    select { score: o.score + 1 }\n}\n"), nil},
		{"a field of another type than its comparand is a type mismatch", one(shop + "%bad(String text) -> %Order {\n    from  $Order o\n    where o.number == text\n}\n"), []string{"type.mismatch"}},
		{"two fields of different types do not compare", one(shop + "%bad() -> %Order {\n    from  $Order o\n    where o.number == o.total\n}\n"), []string{"type.mismatch"}},
		{"arithmetic over an Int field and a Decimal field is a type mismatch", one(shop + "%bad() -> %Order {\n    from  $Order o\n    where o.number * o.total > 1\n}\n"), []string{"type.mismatch"}},
		{"a select entry of another type than its column is a type mismatch", one(shop + "%bad() -> %Name {\n    from   $Order o\n    select { name: o.number }\n}\n"), []string{"type.mismatch"}},
		{"a nullable field does not fill a column that is not nullable", one(shop + "%Score { Int score }\n%bad() -> %Score {\n    from   $Order o\n    select { score: o.score }\n}\n"), []string{"type.mismatch"}},
		{"a limit that is no Int is a type mismatch", one(shop + "%bad(String n) -> %Order {\n    from  $Order o\n    limit n\n}\n"), []string{"type.mismatch"}},
		{"an unknown name in a clause is reported at the name", one(shop + "%bad() -> %Order {\n    from  $Order o\n    where o.number > missing\n}\n"), []string{"name.unknown-name"}},
	}
	runTable(t, rows, sourceCodes)
}

func TestQueryClauseViolationsRejected(t *testing.T) {
	tests := []struct{ fact, text, want string }{
		{"a source has the fields of its entity alone", "%bad() -> %Order {\n    from  $Order o\n    where o.missing == 1\n}\n", `the source "o" has no field "missing"`},
		{"two sources have two variables", "%bad() -> %Order {\n    from  $Order o, $Customer o\n}\n", `two sources of a query have the variable "o"`},
		{"the first source is not optional", "%bad() -> %Order {\n    from  $Order? o\n}\n", `the first source of a query is not optional`},
		{"the where clause states the match of an optional source", "%bad() -> %Name {\n    from   $Customer c, $Order? o\n    where  c.name == \"a\"\n    select { name: c.name }\n}\n", `the where clause states the match of the optional source "o"`},
		{"an equality links every source to another", "%bad() -> %Name {\n    from   $Customer c, $Order o\n    where  c.name == \"a\"\n    select { name: c.name }\n}\n", `it does not link "c"`},
		{"a Float value links no two sources", "%Rate { Float rate }\n$Tier { unique Float rate }\n%bad() -> %Rate {\n    from   $Order o, $Tier t\n    where  o.rate == t.rate\n    select { rate: o.rate }\n}\n", `a Float value does not link two sources`},
		{"a Float value is no group key", "%Rate { Float rate }\n%bad() -> %Rate {\n    from   $Order o\n    group  by o.rate\n    select { rate: o.rate }\n}\n", `a Float value is not a group key`},
		{"a source variable over a view is no group key", "%Tally { Int orders }\n%bad() -> %Tally {\n    from   %Line l\n    group  by l\n    select { orders: count(l) }\n}\n", `the source variable "l" ranges over a projection and is not an entity`},
		{"a query that joins has a select clause", "%bad() -> %Order {\n    from   $Customer c, $Order o\n    where  o.customer == c\n}\n", `a query that joins or groups builds its rows with a select clause`},
		{"a query without a select clause returns the rows of its source", "%bad() -> %Name {\n    from   $Customer c\n}\n", `a query without a select clause returns the rows of its source, "%Customer"`},
		{"a select clause has one entry for each column", "%bad() -> %Sum {\n    from   $Customer c\n    select { name: c.name }\n}\n", `the select clause has one entry for each column of the projection "%Sum"`},
		{"each column has one entry", "%Two { String name, String city }\n%bad() -> %Two {\n    from   $Customer c\n    select { name: c.name, name: c.city }\n}\n", `the select entry "name" is one column of the projection "%Two"`},
		{"a select entry is no entity", "%Ref { $Customer# buyer }\n%bad() -> %Ref {\n    from   $Order o\n    select { buyer: o.customer }\n}\n", `the select entry "o.customer" is an entity`},
		{"a column that an optional source fills is nullable", "%bad() -> %Sum {\n    from   $Customer c, $Order? o\n    where  o.customer == c\n    select { name: c.name, orders: o.number, revenue: o.total, fees: o.fee }\n}\n", `declare the column as "Int?"`},
		{"the max of a nullable field is nullable", "%Top { Int top }\n%bad() -> %Top {\n    from   $Order o\n    select { top: max(o.score) }\n}\n", `absent for a group without a present value`},
		{"a select entry of a grouped query is a group key or an aggregate", "%bad() -> %Name {\n    from   $Customer c\n    group  by c.city\n    select { name: c.name }\n}\n", `of a grouped query is a group key or an aggregate`},
		{"an aggregate stands in a select clause", "%Folded {\n    from   $Order o\n    select { total: sum(o.total) }\n}\n", `the aggregate "sum" stands in a select clause of a query`},
		{"the argument of sum is numeric", "%bad() -> %Name {\n    from   $Customer c\n    select { name: sum(c.name) }\n}\n", `the argument of "sum" is a numeric field`},
		{"the argument of avg is a Decimal or a Float", "%Avg { Int mean }\n%bad() -> %Avg {\n    from   $Order o\n    select { mean: avg(o.number) }\n}\n", `the argument of "avg" is a Decimal or Float field`},
		{"the argument of min has an order in the store", "%Low { Bool low }\n%bad() -> %Low {\n    from   $Order o\n    select { low: min(o.filled) }\n}\n", `the argument of "min" is a field of a numeric, String, Date, Time, or DateTime type`},
		{"a literal zero is no divisor", "%bad() -> %Order {\n    from  $Order o\n    where o.number / 0 > 1\n}\n", `the divisor of "o.number / 0" is the constant zero`},
		{"arithmetic has numeric operands", "%bad() -> %Name {\n    from   $Customer c\n    select { name: c.name + c.city }\n}\n", `the arithmetic "c.name + c.city" has numeric operands`},
		{"a bucket aligns a temporal field", "%Day { Int day }\n%bad(Duration step) -> %Day {\n    from   $Order o\n    group  by bucket(o.number, step)\n    select { day: bucket(o.number, step) }\n}\n", `the first argument of "bucket" is a field of a temporal type`},
		{"a comparison reads a source", "%bad(Int n) -> %Order {\n    from  $Order o\n    where n == 1\n}\n", `a comparison has a field of a source or a column of the result among its operands`},
		{"an absent value is compared for equality", "%bad() -> %Order {\n    from  $Order o\n    where o.score > none\n}\n", `an absent value is compared with "==" or "!="`},
		{"a String test takes String values", "%bad() -> %Order {\n    from  $Order o\n    where contains(o.number, \"1\")\n}\n", `the arguments of "contains" are String values`},
		{"the test exists links its source to the query", "%bad() -> %Name {\n    from   $Customer c\n    where  exists($Order o where o.filled == true)\n    select { name: c.name }\n}\n", `the predicate of "exists" links the source "o" to a source of the query with an equality`},
		{"a select distinct clause stands without an aggregate", "%Count { Int n }\n%bad() -> %Count {\n    from   $Customer c\n    select distinct { n: count(c) }\n}\n", `a select distinct clause stands in a query without a group by clause and without an aggregate`},
		{"a sort key after a select distinct clause is a column", "%bad() -> %Name {\n    from   $Customer c\n    select distinct { name: c.name }\n    sort   c.city\n}\n", `a sort key of a query with a select distinct clause is a column of its rows`},
		{"an entity is no sort key", "%bad() -> %Order {\n    from  $Order o\n    sort  o.customer\n}\n", `an entity is not a sort key`},
		{"a having clause follows a select clause", "%bad() -> %Order {\n    from   $Order o\n    having o.number > 1\n}\n", `a having clause follows a select clause`},
		{"a having clause reads the columns of the result", "%bad() -> %Name {\n    from   $Customer c\n    select { name: c.name }\n    having name == c.name\n}\n", `"c" is a source variable`},
		{"a view with declared columns is no source", "%bad() -> %Name {\n    from   %Name n\n}\n", `the projection "%Name" declares columns and has no rows of its own`},
		{"a query reads the fields of its sources alone", "%bad() -> %Order {\n    from  $Order o\n    where o.customer.name == \"a\"\n}\n", `reading the field "name" of the entity type "$Customer" through the entity "o.customer" requires a join`},
		{"a view reads the fields of its source alone", "%Bought {\n    from   $Order o\n    select { number: o.number, buyer: o.customer.name }\n}\n", `A view reads only the fields of its source. Select "o.customer.id" and join on it in a query.`},
		{"a free query returns the rows of a view", "%bad() -> Channel {\n    from  $Order o\n}\n", `a query returns the rows of a projection`},
		{"a view is not its own source", "%Loop {\n    from   %Loop l\n    select { number: l.number }\n}\n", `the projection "%Loop" is its own source`},
		{"a column of a view with a source is no entity", "%Ref {\n    from   $Order o\n    select { buyer: o.customer }\n}\n", `the column "buyer" of the projection "%Ref" is an entity`},
		{"an entity method calls no query", "%every() -> %Order {\n    from $Order o\n}\n$Order.scan() -> Int {\n    return count(%every())\n}\n", `an entity method calls no query`},
	}
	for _, tt := range tests {
		diags := check(one(shop + tt.text))
		if len(diags) != 1 || diags[0].Reason != "limit.unsupported-syntax" || !strings.Contains(strings.ToLower(diags[0].Message), strings.ToLower(tt.want)) {
			t.Errorf("%s: got %s, want one limit.unsupported-syntax with %q", tt.fact, testsrc.Describe(diags), tt.want)
		}
	}
}

func TestQueryCallYieldsRowsAndErrors(t *testing.T) {
	const queries = shop + "%open(Decimal floor = 1.00) -> %Order {\n    from  $Order o\n    where o.total > floor\n}\n%Line.over(Decimal floor) {\n    from  %Line l\n    where l.withTax > floor\n}\n"
	rows := []row{
		{"a call yields an array of rows whose columns are fields", one(queries + "use() -> Decimal {\n    %Order[] rows = %open(floor: 2.00)\n    %Line[] lines = %Line.over(1.00)\n    return rows[0].total + lines[0].withTax\n}\n"), nil},
		{"a loop reads the columns of each row, and a handler around it receives a failure of the call", one(queries + "use() -> Int {\n    Int n = 0\n    {\n        for o in %open() {\n            n += o.number\n        }\n    } handle {\n        Unavailable! => return -1\n        Cancelled! => return -2\n        Rejected! => return -3\n    }\n    return n\n}\n"), nil},
		{"every arm of a handler on the loop reads the loop variable", one(queries + "Lost!\nfail() -> Decimal { return Lost! }\nuse() {\n    for o in %open() {\n        fail()\n    } handle {\n        any => { log(o.number) }\n    }\n}\n"), nil},
		{"a handler on the loop does not receive a failure of the query", one(queries + "Lost!\nfail() -> Decimal { return Lost! }\nuse() {\n    for o in %open() {\n        log(o.number)\n    } handle {\n        Unavailable! => return\n    }\n}\n"), []string{"handle.dead-arm"}},
		{"a handler around the loop receives a failure of the query and of an argument, and completes without a value", one(queries + "Lost!\nfail() -> Decimal { return Lost! }\nuse() {\n    {\n        for o in %open(fail()) {\n            log(o.number)\n        }\n    } handle {\n        Unavailable! => { log(1) }\n        Lost! => { log(2) }\n    }\n}\n"), nil},
		{"a handler receives the division and range failures of the arithmetic of a query", one(queries + "%ratio() -> %Order {\n    from  $Order o\n    where o.number / o.number == 1\n}\nuse() {\n    {\n        for o in %ratio() {\n            log(o.number)\n        }\n    } handle {\n        DivisionByZero! => { log(1) }\n        OutOfRange! => { log(2) }\n    }\n}\n"), nil},
		{"a handler receives the range failure of the arithmetic of a view that a query reads", one(queries + "use() {\n    {\n        for l in %Line.over(1.00) {\n            log(l.number)\n        }\n    } handle {\n        OutOfRange! => { log(2) }\n    }\n}\n"), nil},
		{"a query without arithmetic does not raise a division failure", one(queries + "use() {\n    {\n        for o in %open() {\n            log(o.number)\n        }\n    } handle {\n        DivisionByZero! => { log(1) }\n    }\n}\n"), []string{"handle.dead-arm"}},
		{"Float arithmetic of a query does not raise a division failure", one(queries + "%fast() -> %Order {\n    from  $Order o\n    where o.rate / o.rate > 1.0\n}\nuse() {\n    {\n        for o in %fast() {\n            log(o.number)\n        }\n    } handle {\n        DivisionByZero! => { log(1) }\n    }\n}\n"), []string{"handle.dead-arm"}},
		{"a row has the identifier of its instance and no other member", one(queries + "use() -> Int {\n    for o in %open() {\n        return o.missing\n    }\n    return 0\n}\n"), []string{"member.unknown"}},
		{"an argument of another type than its parameter is a type mismatch", one(queries + "use() -> Int {\n    return count(%open(\"a\"))\n}\n"), []string{"type.mismatch"}},
		{"a call of a query that no declaration states is an unknown name", one(queries + "use() -> Int {\n    return count(%missing())\n}\n"), []string{"name.unknown-name"}},
		{"a view has the query methods that the program declares on it", one(queries + "use() -> Int {\n    return count(%Line.missing())\n}\n"), []string{"member.unknown"}},
		{"the implicit view of an entity of another module is not visible",
			[]testsrc.File{{Module: "lib", Path: "lib.ri", Text: shop}, {Module: "app", Path: "app.ri", Text: "%mine() -> lib::%Order {\n    from lib::%Order o\n}\n"}},
			[]string{"module.unpublished-member", "module.unpublished-member"}},
		{"a view with a source is visible in every module",
			[]testsrc.File{{Module: "lib", Path: "lib.ri", Text: shop}, {Module: "app", Path: "app.ri", Text: "%mine(Decimal floor) -> lib::%Line {\n    from  lib::%Line l\n    where l.total > floor\n}\nuse() -> Decimal {\n    for l in %mine(1.00) {\n        return l.withTax\n    }\n    return 0.00\n}\n"}},
			nil},
	}
	runTable(t, rows, sourceCodes)
}

func TestCheckerRecordsViewColumns(t *testing.T) {
	c, diags := checked(one(shop + "%fees() -> %Sum {\n    from   $Customer c, $Order? o\n    where  o.customer == c\n    group  by c\n    select { name: c.name, orders: count(o), revenue: sum(o.total), fees: sum(o.fee) }\n    sort   revenue\n}\n"))
	if len(diags) > 0 {
		t.Fatalf("the program is rejected: %s", testsrc.Describe(diags))
	}
	columns := func(name string) string {
		var parts []string
		for _, f := range c.p.Columns(c.p.Table.Lookup("", name)) {
			parts = append(parts, syntax.Print(c.p.Table.Type(f.Type))+" "+f.Name)
		}
		return strings.Join(parts, ", ")
	}
	if got, want := columns("%Line"), "Int number, $Customer# buyer, Decimal total, Decimal withTax"; got != want {
		t.Errorf("the columns of a view with a source are %q, want %q", got, want)
	}
	if got, want := columns("%Customer"), "$Customer# id, String name, String city"; got != want {
		t.Errorf("the columns of an implicit view are %q, want %q", got, want)
	}
	for _, f := range c.p.Files {
		for _, d := range f.Decls {
			q, ok := d.(*syntax.Query)
			if !ok {
				continue
			}
			if rows := c.p.QueryRows(q); rows == nil || rows.Name != "%Sum" {
				t.Errorf("the rows of the query are %v, want the view %%Sum", rows)
			}
			first, second := c.p.QuerySourceOf(q.Clauses.From[0]), c.p.QuerySourceOf(q.Clauses.From[1])
			if first == nil || first.Entity == nil || first.Entity.Name != "$Customer" || first.Optional {
				t.Errorf("the first source is %+v, want the entity $Customer", first)
			}
			if second == nil || second.Entity == nil || second.Entity.Name != "$Order" || !second.Optional {
				t.Errorf("the second source is %+v, want the optional entity $Order", second)
			}
			key := q.Clauses.Sort[0].Path.(*syntax.Name)
			if root, found := c.p.QueryRootOf(key); !found || root.Source != nil || root.Column != 2 {
				t.Errorf("the sort key denotes %+v, want the column of the result at index 2", root)
			}
		}
	}
}
