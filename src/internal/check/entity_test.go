// This file tests the rules of an entity: a field and a method of one name, the
// identifier of an entity, a lookup by a unique field, a get-or-create with its
// initializer list and its then block, the visibility of fields, the purity of a
// method, the failures of a call that commits, an entity where a parameter or a
// result of a service method has the type of its identity, and the participants,
// the invariant, and the lifecycle transitions of a transaction.
package check

import (
	"slices"
	"testing"

	"ritchie.dev/internal/syntax"

	"ritchie.dev/internal/testsrc"
)

const pets = "$Pet {\n    unique Int tag\n    String name\n    Int food = 1\n}\n$Pet.food() -> Int { return self.food }\n$Pet.eat(Int n) { self.food -= n }\n"

func TestEntityFormsAreChecked(t *testing.T) {
	rows := []row{
		{"an entity has a field and a method of one name", one(pets), nil},
		{"an entity has one method of a name", one(pets + "$Pet.food() -> Int { return 1 }\n"), []string{"method.duplicate-declaration"}},
		{"a struct has no field and method of one name", one("Tin { Int food }\nTin.food() -> Int { return self.food }\n"), []string{"member.duplicate-declaration"}},
		{"a creation stands as a statement", one(pets + "use() {\n    create $Pet { tag: 1, name: \"a\" }\n}\n"), nil},
		{"a reference has the identifier of its instance", one(pets + "use($Pet a, $Pet b) {\n    $Pet# id = a.id\n    log(id == b.id)\n    log(a == b)\n}\n"), nil},
		{"the identifier of an instance is not assigned", one(pets + "$Pet.move($Pet# to) { self.id = to }\n"), []string{"assignment.invalid-target"}},
		{"the identity of an entity and UUId stand for each other in the declaring module", one(pets + "use($Pet a, UUId u) {\n    UUId id = a.id\n    $Pet# back = u\n    log(id)\n    log(back)\n}\n"), nil},
		{"the identity of an entity does not stand for UUId in another module",
			[]testsrc.File{{Module: "lib", Path: "lib.ri", Text: pets}, {Module: "app", Path: "app.ri", Text: "use(lib::$Pet# id) {\n    UUId u = id\n    log(u)\n}\n"}},
			[]string{"type.mismatch"}},
		{"the identities of two entities do not stand for each other", one(pets + "$Owner { String name }\nuse($Pet a) {\n    $Owner# o = a.id\n    log(o)\n}\n"), []string{"type.mismatch"}},
		{"a field of an entity is read in the methods of the entity alone", one(pets + "use($Pet a) {\n    log(a.food)\n}\n"), []string{"module.unpublished-member"}},
		{"a lookup states the identifier or a unique field", one(pets + "use($Pet# id) {\n    $Pet a = $Pet[id]\n    $Pet b = $Pet[tag: 1]\n    log(a == b)\n}\n"), nil},
		{"a lookup by a field that is not unique is rejected", one(pets + "use() {\n    $Pet a = $Pet[name: \"a\"]\n    log(a.id)\n}\n"), []string{"member.unknown"}},
		{"a lookup by an unknown field is rejected", one(pets + "use() {\n    $Pet a = $Pet[colour: \"a\"]\n    log(a.id)\n}\n"), []string{"member.unknown"}},
		{"a get-or-create supplies the unique field by its lookup and the other fields by name", one(pets + "use() {\n    $Pet a = $Pet[tag: 1] else create $Pet { name: \"a\" }\n    log(a.id)\n}\n"), nil},
		{"a get-or-create stands as a statement", one(pets + "use() {\n    $Pet[tag: 1] else create $Pet { name: \"a\" }\n}\n"), nil},
		{"a get-or-create with a then block stands as a statement and as the value of a declaration of one variable", one(pets + "use() {\n    $Pet[tag: 1] else create $Pet { name: \"a\" } then {\n        log(1)\n    }\n    $Pet b = $Pet[tag: 2] else create $Pet { name: \"b\" } then {\n        log(2)\n    }\n    log(b.id)\n}\n"), nil},
		{"a declaration of two variables takes the reference and whether the get-or-create created the instance", one(pets + "use() {\n    $Pet a, Bool created = $Pet[tag: 1] else create $Pet { name: \"a\" }\n    log(a.id)\n    log(created)\n}\n"), nil},
		{"a declaration of one Bool variable takes whether the get-or-create created the instance", one(pets + "use() {\n    Bool created = $Pet[tag: 1] else create $Pet { name: \"a\" }\n    log(created)\n}\n"), nil},
		{"a declaration of one variable of another type takes no get-or-create", one(pets + "use() {\n    Int n = $Pet[tag: 1] else create $Pet { name: \"a\" }\n    log(n)\n}\n"), []string{"type.mismatch"}},
		{"a variable that the program declares for the reference of a get-or-create is read", one(pets + "use() {\n    $Pet a, Bool created = $Pet[tag: 1] else create $Pet { name: \"a\" }\n    log(created)\n}\n"), []string{"variable.unread"}},
		{"a get-or-create that yields whether it created the instance takes a handler", one(pets + "use() {\n    $Pet a, Bool created = $Pet[tag: 1] else create $Pet { name: \"a\" } handle {\n        Duplicate! => return\n    }\n    log(a.id)\n    log(created)\n    $Pet[tag: 2] else create $Pet { name: \"b\" } then {\n        log(2)\n    } handle {\n        Duplicate! => return\n    }\n}\n"), nil},
		{"a method of an entity whose body does not use self is called on its type", one(pets + "$Pet.sound() -> String { return \"woof\" }\nuse() {\n    log($Pet.sound())\n}\n"), nil},
		{"a method of an entity whose body does not use self is not called on a reference", one(pets + "$Pet.sound() -> String { return \"woof\" }\nuse($Pet a) {\n    log(a.sound())\n}\n"), []string{"call.receiver-kind"}},
		{"a method without self creates one instance of its entity", one(pets + "$Pet.born(Int tag) -> $Pet {\n    return create $Pet { tag: tag, name: \"a\" }\n}\nuse() {\n    $Pet a = $Pet.born(1) handle {\n        Duplicate! => return\n        Rejected! => return\n    }\n    log(a.id)\n}\n"), nil},
		{"a call of a method that loads no instance does not raise NotFound!", one(pets + "$Pet.born(Int tag) -> $Pet {\n    return create $Pet { tag: tag, name: \"a\" }\n}\nuse() {\n    $Pet a = $Pet.born(1) handle {\n        NotFound! => return\n    }\n    log(a.id)\n}\n"), []string{"handle.dead-arm"}},
		{"a method without self creates two instances", one(pets + "$Pet.litter() {\n    create $Pet { tag: 1, name: \"a\" }\n    create $Pet { tag: 2, name: \"b\" }\n}\n"), nil},
		{"a method without self creates an instance in each execution of a loop", one(pets + "$Pet.litter(Int n) {\n    for i in range(n) {\n        create $Pet { tag: i, name: \"a\" }\n    }\n}\n"), nil},
		{"a method that creates an instance changes a participant", one(pets + "$Pet.born($Pet parent, Int tag) {\n    parent.food -= 1\n    create $Pet { tag: tag, name: \"a\" }\n}\n"), nil},
		{"a method without self creates no instance of another entity", one(pets + "$Owner { String name }\n$Pet.adopt() {\n    create $Owner { name: \"a\" }\n}\n"), []string{"limit.unsupported-syntax"}},
		{"a method with self creates no instance of another entity", one(pets + "$Owner { String name }\n$Pet.adopt() {\n    create $Owner { name: self.name }\n}\n"), []string{"limit.unsupported-syntax"}},
		{"a closure in a method looks up no instance", one(pets + "$Pet.later(Int tag) {\n    () -> Bool there = () => has($Pet, tag: tag)\n    log(there())\n}\n"), []string{"limit.unsupported-syntax"}},
		{"a method looks up no instance of another entity", one(pets + "$Owner { unique String name }\n$Pet.owned() -> Bool { return has($Owner, name: self.name) }\n"), []string{"limit.unsupported-syntax"}},
		{"an invariant looks up no instance", one(pets + "$Pet.__invariants() -> Bool { return has($Pet, tag: self.tag) }\n"), []string{"limit.unsupported-syntax"}},
		{"a call of a method that looks up an instance raises NotFound!", one(pets + "$Pet.named(Int tag) -> String {\n    $Pet b = $Pet[tag: tag] handle {\n        NotFound! => return \"\"\n    }\n    return b.name\n}\nuse() {\n    String s = $Pet.named(1) handle {\n        NotFound! => resume \"\"\n    }\n    log(s)\n}\n"), nil},
		{"a method without self that looks up an instance publishes an event", one(pets + "Pets~> {\n    Seen { Int tag }\n}\n$Pet.see(Int tag) {\n    $Pet b = $Pet[tag: tag]\n    Pets~>Seen { tag: b.tag }\n}\n"), nil},
		{"a closure in a method creates no instance", one(pets + "$Pet.later(Int tag) {\n    () -> $Pet born = () => create $Pet { tag: tag, name: \"a\" }\n    log(born())\n}\n"), []string{"limit.unsupported-syntax"}},
		{"an invariant creates no instance", one(pets + "$Pet.twin() { create $Pet { tag: self.tag + 1, name: self.name } }\n$Pet.__invariants() -> Bool {\n    self.twin()\n    return true\n}\n"), []string{"limit.unsupported-syntax"}},
		{"a method without self that creates no instance publishes no event", one(pets + "Pets~> {\n    Seen { Int tag }\n}\n$Pet.see(Int tag) {\n    Pets~>Seen { tag: tag }\n}\n"), []string{"limit.unsupported-syntax"}},
		{"a call of a method that stores through a struct method on a field raises the failures of a commit", one("Counter { Int n }\nCounter.bump() { self.n += 1 }\n$Pet { Counter meals }\n$Pet.feed() { self.meals.bump() }\nuse($Pet a) {\n    a.feed() handle {\n        Duplicate! => log(1)\n    }\n}\n"), nil},
		{"an entity declares no field with the name of its built-in identifier", one("$Pet { Int id }\n"), []string{"member.duplicate-declaration"}},
		{"a get-or-create with a then block as the value of an assignment is a limit", one(pets + "use($Pet a) {\n    a = $Pet[tag: 1] else create $Pet { name: \"a\" } then {\n        log(1)\n    }\n    log(a.id)\n}\n"), []string{"limit.unsupported-syntax"}},
		{"a get-or-create that supplies its unique field in the initializer list is rejected", one(pets + "use() {\n    $Pet a = $Pet[tag: 1] else create $Pet { tag: 1, name: \"a\" }\n    log(a.id)\n}\n"), []string{"call.duplicate-argument"}},
		{"a get-or-create that leaves a field without a default out is rejected", one(pets + "use() {\n    $Pet a = $Pet[tag: 1] else create $Pet {}\n    log(a.id)\n}\n"), []string{"call.missing-argument"}},
		{"a get-or-create by a field that is not unique is rejected", one(pets + "use() {\n    $Pet a = $Pet[name: \"a\"] else create $Pet { tag: 1 }\n    log(a.id)\n}\n"), []string{"member.unknown"}},
		{"a get-or-create by the identifier is a limit", one(pets + "use($Pet# id) {\n    $Pet a = $Pet[id] else create $Pet { tag: 1, name: \"a\" }\n    log(a.id)\n}\n"), []string{"limit.unsupported-syntax"}},
		{"a get-or-create with a positional initializer is a limit", one(pets + "use() {\n    $Pet a = $Pet[tag: 1] else create $Pet { \"a\" }\n    log(a.id)\n}\n"), []string{"limit.unsupported-syntax"}},
		{"a get-or-create creates an instance of the entity that it looks up", one(pets + "$Owner { String name }\nuse() {\n    $Pet a = $Pet[tag: 1] else create $Owner { name: \"a\" }\n    log(a.id)\n}\n"), []string{"type.mismatch"}},
		{"a method of an entity calls a method of its entity on self", one(pets + "$Pet.twice(Int n) -> Int {\n    self.eat(n)\n    self.eat(n)\n    return self.food()\n}\n"), nil},
		{"a method with self creates an instance of its entity", one(pets + "$Pet.twin() {\n    create $Pet { tag: self.tag + 1, name: self.name }\n}\n"), nil},
		{"a method of an entity looks up an instance of the entity", one(pets + "$Pet.other() -> Bool {\n    $Pet b = $Pet[tag: 2]\n    return b == self\n}\n"), nil},
		{"a method of an entity calls a method on a local variable that holds an instance", one(pets + "$Pet.feed($Pet# other) {\n    $Pet me = self\n    me.eat(1)\n}\n"), nil},
		{"a method of an entity reads no clock", one(pets + "$Pet.late() -> Bool {\n    DateTime t = r::Clock.time()\n    return t > 2026-01-01T00:00:00Z\n}\n"), []string{"limit.unsupported-syntax"}},
		{"a call of a method raises NotFound!", one(pets + "use($Pet a) {\n    Int n = a.food() handle {\n        NotFound! => resume 0\n    }\n    log(n)\n}\n"), nil},
		{"a call of a method that stores to a field raises the failures of a commit", one(pets + "use($Pet a) {\n    a.eat(1) handle {\n        Duplicate! => log(1)\n        Frozen! => log(2)\n        Rejected! => log(3)\n    }\n}\n"), nil},
		{"a call of a method that calls a method that stores to a field raises the failures of a commit", one(pets + "$Pet.snack() { self.eat(1) }\nuse($Pet a) {\n    a.snack() handle {\n        Duplicate! => log(1)\n    }\n}\n"), nil},
		{"a call of a method that stores to no field does not raise the failures of a commit", one(pets + "use($Pet a) {\n    Int n = a.food() handle {\n        Duplicate! => resume 0\n    }\n    log(n)\n}\n"), []string{"handle.dead-arm"}},
		{"a creation and a get-or-create raise Duplicate!", one(pets + "use($Pet a) {\n    $Pet b = create $Pet { tag: 1, name: \"b\" } handle {\n        Duplicate! => resume a\n    }\n    $Pet c = $Pet[tag: 2] else create $Pet { name: \"c\" } handle {\n        Duplicate! => resume a\n    }\n    log(b == c)\n}\n"), nil},
		{"a lookup with get yields a nullable entity and one with has yields a Bool", one(pets + "use($Pet a) {\n    $Pet? b = $Pet.get(tag: 1)\n    $Pet? c = $Pet.get(a.id)\n    Bool d = has($Pet, tag: 1) and has($Pet, a.id)\n    log(b == c and d)\n}\n"), nil},
		{"a lookup with get does not yield an entity", one(pets + "use() {\n    $Pet a = $Pet.get(tag: 1)\n    log(a.id)\n}\n"), []string{"type.mismatch"}},
		{"a lookup with get does not raise NotFound!", one(pets + "use($Pet a) {\n    $Pet? b = $Pet.get(tag: 1) handle {\n        NotFound! => resume none\n    }\n    log(b == none)\n}\n"), []string{"handle.dead-arm"}},
		{"a method without self does not have the name of a lookup", one(pets + "$Pet.get(Int n) -> Int { return n }\n"), []string{"limit.unsupported-syntax"}},
		{"a method of an entity tests for an instance of the entity", one(pets + "$Pet.other() -> Bool {\n    return has($Pet, tag: self.tag + 1)\n}\n"), nil},
		{"a variable _ for a lookup stays unread and is declared again", one(pets + "use() {\n    $Pet _ = $Pet[tag: 1]\n    $Pet _, Bool _ = $Pet[tag: 2] else create $Pet { name: \"a\" }\n}\n"), nil},
		{"a lookup raises NotFound! and not Duplicate!", one(pets + "use($Pet a) {\n    $Pet b = $Pet[tag: 1] handle {\n        NotFound! => resume a\n        Duplicate! => resume a\n    }\n    log(b == a)\n}\n"), []string{"handle.dead-arm"}},
		{"a result of a service method that is an identity takes an entity", one(pets + "@Shop {}\n@Shop.find(Int tag) -> $Pet# {\n    return $Pet[tag: tag]\n}\n"), nil},
		{"a nullable result of a service method that is an identity takes an entity and a nullable entity", one(pets + "@Shop {}\n@Shop.find(Int tag) -> $Pet#? {\n    return $Pet[tag: tag]\n}\n@Shop.same($Pet#? id) -> $Pet#? {\n    $Pet? a = none\n    return a\n}\n"), nil},
		{"each result of a service method that is an identity takes an entity", one(pets + "@Shop {}\n@Shop.pair(Int tag) -> ($Pet#, Int) {\n    $Pet a = $Pet[tag: tag]\n    return a, tag\n}\n"), nil},
		{"a parameter of a service method that is an identity takes an entity", one(pets + "@Shop {}\n@Shop.food($Pet# id, $Pet#? other = none) -> Int {\n    return $Pet[id].food()\n}\nuse($Pet a) {\n    log(@Shop.food(a))\n    log(@Shop.food(id: a, other: a))\n}\n"), nil},
		{"a result of a service method that is an identity does not take a nullable entity", one(pets + "@Shop {}\n@Shop.find($Pet#? id) -> $Pet# {\n    $Pet? a = none\n    return a\n}\n"), []string{"type.mismatch"}},
		{"a result of a service method does not take an entity of another type", one(pets + "$Owner { String name }\n@Shop {}\n@Shop.find(Int tag) -> $Owner# {\n    return $Pet[tag: tag]\n}\n"), []string{"type.mismatch"}},
		{"a result of a service method that is a list of identities does not take a list of entities", one(pets + "@Shop {}\n@Shop.all(Int tag) -> $Pet#[] {\n    $Pet[] found = [$Pet[tag: tag]]\n    return found\n}\n"), []string{"type.mismatch"}},
		{"an identity is not an entity at a result of a service method", one(pets + "@Shop {}\n@Shop.find(Int tag) -> $Pet# {\n    return $Pet[tag: tag]\n}\nuse() {\n    $Pet a = @Shop.find(1)\n    log(a.id)\n}\n"), []string{"type.mismatch"}},
		{"an identity takes no entity outside a service method", one(pets + "find(Int tag) -> $Pet# {\n    return $Pet[tag: tag]\n}\nkeep($Pet# id) {\n    log(id)\n}\nuse($Pet a) {\n    $Pet# id = a\n    keep(a)\n    log(id)\n}\n"), []string{"type.mismatch", "type.mismatch", "type.mismatch"}},
	}
	runTable(t, rows, sourceCodes)
}

func TestTransactionInstancesAreChecked(t *testing.T) {
	rows := []row{
		{"a field of a participant is read and stored in the methods of the entity", one(pets + "$Pet.share($Pet with, $Pet[] all) {\n    with.food += self.food\n    for p in all {\n        p.food += 1\n    }\n    all[0].food = 0\n}\n"), nil},
		{"a method of the entity is called on a participant in the transaction of the caller", one(pets + "$Pet.share($Pet with, $Pet[] all) {\n    with.eat(1)\n    all[0].eat(1)\n    for p in all {\n        p.eat(1)\n    }\n}\n"), nil},
		{"a method of the entity is called on a local variable that holds an instance", one(pets + "$Pet.share($Pet with) {\n    $Pet held = with\n    held.eat(1)\n}\n"), nil},
		{"a call of a method with a participant raises the failures of a commit", one(pets + "$Pet.heavier($Pet than) -> Bool { return self.food > than.food }\nuse($Pet a) {\n    Bool h = a.heavier(a) handle {\n        Frozen! => resume false\n    }\n    log(h)\n}\n"), nil},
		{"a lifecycle transition stands on self and on a participant", one(pets + "$Pet.close($Pet other, $Pet[] all) {\n    self.freeze()\n    other.archive()\n    all[0].freeze()\n}\n"), nil},
		{"a call of a method that holds a lifecycle transition raises the failures of a commit", one(pets + "$Pet.close() { self.freeze() }\nuse($Pet a) {\n    a.close() handle {\n        Frozen! => log(1)\n    }\n}\n"), nil},
		{"a lifecycle transition stands in no function outside the entity", one(pets + "use($Pet a) {\n    a.freeze()\n}\n"), []string{"member.unknown"}},
		{"a lifecycle transition stands on a local variable that holds an instance", one(pets + "$Pet.close() {\n    $Pet me = self\n    me.archive()\n}\n"), nil},
		{"a lifecycle transition takes no argument", one(pets + "$Pet.close() { self.freeze(1) }\n"), []string{"call.extra-argument"}},
		{"a lifecycle transition has no value", one(pets + "$Pet.close() -> Int {\n    Int n = self.freeze()\n    return n\n}\n"), []string{"expression.arity"}},
		{"a method of an entity does not declare the name of a lifecycle transition", one(pets + "$Pet.archive() { self.food = 0 }\n"), []string{"limit.unsupported-syntax"}},
		{"the invariant of an entity takes no parameter and returns Bool", one(pets + "$Pet.__invariants() -> Bool { return self.food >= 0 }\n"), nil},
		{"an invariant with a parameter is rejected", one(pets + "$Pet.__invariants(Int least) -> Bool { return self.food >= least }\n"), []string{"limit.unsupported-syntax"}},
		{"an invariant with another result is rejected", one(pets + "$Pet.__invariants() -> Int { return self.food }\n"), []string{"limit.unsupported-syntax"}},
		{"an invariant that stores to a field is rejected", one(pets + "$Pet.__invariants() -> Bool {\n    self.food = 0\n    return true\n}\n"), []string{"limit.unsupported-syntax"}},
		{"an invariant reads no clock", one(pets + "$Pet.__invariants() -> Bool {\n    DateTime t = r::Clock.time()\n    return t > 2026-01-01T00:00:00Z\n}\n"), []string{"limit.unsupported-syntax"}},
	}
	runTable(t, rows, sourceCodes)
}

func TestMethodReadsFieldsReachedByInstance(t *testing.T) {
	const text = "$Pet {\n    unique Int tag\n    String name\n    Int food = 1\n    Int age = 0\n}\n" +
		"$Pet.food() -> Int { return self.food }\n" +
		"$Pet.older($Pet than) -> Bool { return self.age > than.age }\n" +
		"$Pet.feed($Pet[] all) {\n    for p in all {\n        p.food += self.food()\n    }\n    if self.older(all[0]) {\n        all[0].name = \"young\"\n    }\n}\n" +
		"$Pet.label() -> String { return f\"{self.id}\" }\n"
	c, diags := checked(one(text))
	if len(diags) > 0 {
		t.Fatalf("the program is rejected: %v", diags)
	}
	wants := map[string][]string{"food": {"food"}, "older": {"age"}, "feed": {"age", "food", "name"}, "label": nil}
	for _, f := range c.p.Files {
		for _, d := range f.Decls {
			m, ok := d.(*syntax.Func)
			if !ok {
				continue
			}
			if got := c.p.Reads(m); !slices.Equal(got, wants[m.Name]) {
				t.Errorf("the fields that %s reads = %q, want %q", m.Name, got, wants[m.Name])
			}
		}
	}
}

func TestDeltaFieldsAreMentionedInDeltaStoresAlone(t *testing.T) {
	const text = "$Page {\n    unique Int number\n    Int views = 0\n    Int8 small = 0\n    Float ratio = 0.0\n    Int limit = 9\n    String title = \"\"\n}\n" +
		"$Page.view() { self.views += 1 }\n" +
		"$Page.kernel() { self.views = self.views - 2 }\n" +
		"$Page.both($Page other) {\n    self.views += 1\n    other.small -= 1\n    self.title = \"t\"\n}\n" +
		"$Page.read() -> Int {\n    self.views += 1\n    return self.views\n}\n" +
		"$Page.twice() { self.views += self.views }\n" +
		"$Page.reversed() { self.views = 1 - self.views }\n" +
		"$Page.plain() { self.views = 5 }\n" +
		"$Page.joined() {\n    self.views += 1\n    self.read()\n}\n" +
		"$Page.float() { self.ratio += 1.0 }\n" +
		"$Page.key() { self.number += 1 }\n" +
		"$Page.other($Page from) { self.views = from.views + 1 }\n" +
		"$Page.add(Int n) { self.views += n }\n" +
		"$Page.book(Int n) -> Bool {\n    if self.views + n > self.limit { return false }\n    self.add(n)\n    return true\n}\n" +
		"$Page.through() { self.add(1) }\n"
	c, diags := checked(one(text))
	if len(diags) > 0 {
		t.Fatalf("the program is rejected: %v", diags)
	}
	wants := map[string][]string{"view": {"views"}, "kernel": {"views"}, "both": {"small", "views"}, "add": {"views"}, "through": {"views"}}
	for _, f := range c.p.Files {
		for _, d := range f.Decls {
			m, ok := d.(*syntax.Func)
			if !ok {
				continue
			}
			if got := c.p.Deltas(m); !slices.Equal(got, wants[m.Name]) {
				t.Errorf("the fields that %s adds to = %q, want %q", m.Name, got, wants[m.Name])
			}
		}
	}
}

func TestStructMethodChangesReceiverByStoreOrCall(t *testing.T) {
	const text = "Part { Int n }\n" +
		"Part.read() -> Int { return self.n }\n" +
		"Part.set() { self.n = 1 }\n" +
		"Whole {\n    Part part\n    Part[] parts\n    Int n\n}\n" +
		"Whole.read() -> Int { return self.part.read() + self.n }\n" +
		"Whole.add() { self.n += 1 }\n" +
		"Whole.element() { self.parts[0].n = 2 }\n" +
		"Whole.through() { self.part.set() }\n" +
		"Whole.twice() { self.through() }\n" +
		"Whole.local() -> Int {\n    Part p = self.part\n    p.set()\n    return p.n\n}\n" +
		"Whole.even(Int k) -> Bool {\n    if k == 0 { return true }\n    return self.odd(k - 1)\n}\n" +
		"Whole.odd(Int k) -> Bool {\n    if k == 0 {\n        self.n = 0\n        return false\n    }\n    return self.even(k - 1)\n}\n"
	c, diags := checked(one(text))
	if len(diags) > 0 {
		t.Fatalf("the program is rejected: %v", diags)
	}
	c.p.Settle()
	wants := map[string]bool{"Part.set": true, "Whole.add": true, "Whole.element": true, "Whole.through": true, "Whole.twice": true, "Whole.even": true, "Whole.odd": true}
	for _, f := range c.p.Files {
		for _, d := range f.Decls {
			m, ok := d.(*syntax.Func)
			if !ok {
				continue
			}
			name := c.p.Table.Of(m).Owner.Name + "." + m.Name
			if got := c.p.Mutator(m); got != wants[name] {
				t.Errorf("%s changes its receiver = %t, want %t", name, got, wants[name])
			}
		}
	}
}
