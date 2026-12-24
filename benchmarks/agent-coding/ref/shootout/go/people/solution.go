package main

import (
	"fmt"
	"strings"
)

// Person is one entry of the people list.
type Person struct {
	Name string
	Age  int
}

func keep(people []Person, pred func(Person) bool) []Person {
	var out []Person
	for _, p := range people {
		if pred(p) {
			out = append(out, p)
		}
	}
	return out
}

func sortedBy(people []Person, key func(Person) int) []Person {
	out := append([]Person(nil), people...)
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && key(out[j-1]) > key(out[j]); j-- {
			out[j-1], out[j] = out[j], out[j-1]
		}
	}
	return out
}

func both(a, b func(Person) bool) func(Person) bool {
	return func(p Person) bool { return a(p) && b(p) }
}

func solve() string {
	people := []Person{{"ada", 36}, {"bo", 17}, {"cy", 52}, {"dee", 29}, {"ed", 64}}
	limit := 60
	adult := func(p Person) bool { return p.Age >= 18 }
	young := func(p Person) bool { return p.Age < limit }
	chosen := sortedBy(keep(people, both(adult, young)), func(p Person) int { return -p.Age })
	var lines []string
	for _, p := range chosen {
		lines = append(lines, fmt.Sprintf("%s %d", p.Name, p.Age))
	}
	lines = append(lines, fmt.Sprint(len(people)))
	return strings.Join(lines, "\n")
}

func main() {
	total := 0
	var last string
	for range 100000 {
		last = solve()
		total += len(last)
	}
	fmt.Println(last)
	fmt.Printf("checksum %d\n", total)
}
