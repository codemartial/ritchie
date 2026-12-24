package main

import "fmt"

func sink(grid [][]int, r, c int) {
	if r < 0 || c < 0 || r >= len(grid) || c >= len(grid[r]) || grid[r][c] != 1 {
		return
	}
	grid[r][c] = 0
	sink(grid, r+1, c)
	sink(grid, r-1, c)
	sink(grid, r, c+1)
	sink(grid, r, c-1)
}

func solve() string {
	rows := []string{"11000", "11011", "00100", "10011", "10001"}
	grid := make([][]int, len(rows))
	for i, row := range rows {
		grid[i] = make([]int, len(row))
		for j := range len(row) {
			if row[j] == '1' {
				grid[i][j] = 1
			}
		}
	}
	islands := 0
	for r := range grid {
		for c := range grid[r] {
			if grid[r][c] == 1 {
				islands++
				sink(grid, r, c)
			}
		}
	}
	return fmt.Sprintf("islands %d", islands)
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
