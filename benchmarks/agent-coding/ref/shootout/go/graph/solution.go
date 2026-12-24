package main

import (
	"fmt"
	"sort"
	"strings"
)

func solve() string {
	edges := []string{"a-b", "b-c", "a-d", "d-e", "e-c", "f-g"}
	adj := map[string][]string{}
	for _, e := range edges {
		x, y, _ := strings.Cut(e, "-")
		adj[x] = append(adj[x], y)
		adj[y] = append(adj[y], x)
	}
	dist := map[string]int{"a": 0}
	queue := []string{"a"}
	for head := 0; head < len(queue); head++ {
		node := queue[head]
		for _, next := range adj[node] {
			if _, seen := dist[next]; !seen {
				dist[next] = dist[node] + 1
				queue = append(queue, next)
			}
		}
	}
	names := make([]string, 0, len(adj))
	for n := range adj {
		names = append(names, n)
	}
	sort.Strings(names)
	lines := make([]string, 0, len(names))
	for _, n := range names {
		if d, ok := dist[n]; ok {
			lines = append(lines, fmt.Sprintf("%s %d", n, d))
		} else {
			lines = append(lines, n+" -")
		}
	}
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
