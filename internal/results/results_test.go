package results

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestClean(t *testing.T) {
	now := time.Date(2026, 11, 28, 9, 59, 0, 0, time.UTC) // 23:59 on the 28th in UTC+14
	got := clean(map[string]map[string]entry{
		"2026-02-30": {"sudoku": {S: 1}},
		"26-11-28":   {"sudoku": {S: 1}},
		"2026-11-29": {"sudoku": {S: 1}},
		"2026-11-27": {
			"Sudoku":                {S: 1},
			strings.Repeat("a", 33): {S: 1},
			"killer-sudoku":         {S: 372.9, Done: true, Level: "Medium"},
			"a":                     {S: -1},
			"b":                     {S: 1e9, Level: "hard"},
		},
	}, now)
	slices.SortFunc(got, func(x, y row) int { return strings.Compare(x.game, y.game) })
	want := []row{
		{day: "2026-11-27", game: "a"},
		{day: "2026-11-27", game: "b", seconds: 604800, level: "hard"},
		{day: "2026-11-27", game: "killer-sudoku", seconds: 372, done: true},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("clean = %+v\nwant %+v", got, want)
	}
	// A minute later the 29th has begun in UTC+14.
	if got := clean(map[string]map[string]entry{"2026-11-29": {"sudoku": {S: 1}}}, now.Add(time.Minute)); len(got) != 1 {
		t.Fatalf("at 10:00Z the 29th should be kept, got %+v", got)
	}
}
