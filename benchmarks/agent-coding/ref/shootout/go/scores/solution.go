package main

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

const data = `ada: 90
bo : 75
ada:80
cy: x
bo: 85
dee:100`

func solve() string {
	scores := map[string][]int{}
	malformed := 0
	for _, line := range strings.Split(data, "\n") {
		name, raw, _ := strings.Cut(line, ":")
		score, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil {
			malformed++
			continue
		}
		name = strings.TrimSpace(name)
		scores[name] = append(scores[name], score)
	}
	names := make([]string, 0, len(scores))
	for n := range scores {
		names = append(names, n)
	}
	sort.Strings(names)
	var lines []string
	for _, n := range names {
		total, best := 0, 0
		for i, s := range scores[n] {
			total += s
			if i == 0 || s > best {
				best = s
			}
		}
		lines = append(lines, fmt.Sprintf("%s: n=%d avg=%d best=%d", n, len(scores[n]), total/len(scores[n]), best))
	}
	lines = append(lines, fmt.Sprintf("malformed %d", malformed))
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
