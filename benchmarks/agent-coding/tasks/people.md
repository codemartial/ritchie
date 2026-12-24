Write higher-order helpers over a record type.

- Define a record type `Person` with fields `name` (text) and `age` (integer).
- Write `keep(people, pred)`, which returns the people for whom the predicate (a function from Person to boolean) is true, in order; `sortedBy(people, key)`, which returns a stable insertion sort of the people by an integer key function in ascending key order, implemented by hand rather than with a library sort; and `both(a, b)`, which takes two predicates and returns a predicate that is true when both are.
- In `solve`, with people ada 36, bo 17, cy 52, dee 29, and ed 64, and a local variable `limit = 60`, build an `adult` predicate (age at least 18) and a `young` predicate (age below `limit`, captured by the closure), keep the people satisfying both, and sort them by age descending by passing a key closure that negates the age. Output `NAME AGE` for each, then output the number of people in the original list.
