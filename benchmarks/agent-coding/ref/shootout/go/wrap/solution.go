package main

import (
	"fmt"
	"strings"
)

func solve() string {
	text := "the quick brown fox jumps over the lazy dog and keeps running far away"
	width := 16
	var wrapped []string
	line := ""
	for _, w := range strings.Fields(text) {
		switch {
		case line == "":
			line = w
		case len(line)+1+len(w) <= width:
			line += " " + w
		default:
			wrapped = append(wrapped, line)
			line = w
		}
	}
	if line != "" {
		wrapped = append(wrapped, line)
	}
	out := make([]string, len(wrapped))
	for i, l := range wrapped {
		out[i] = fmt.Sprintf("%d %s", len(l), l)
	}
	return strings.Join(out, "\n")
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
