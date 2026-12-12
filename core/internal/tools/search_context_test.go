package tools_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

type contextMatch struct {
	Path   string   `json:"path"`
	Line   int      `json:"line"`
	Before []string `json:"context_before"`
	After  []string `json:"context_after"`
}

type countedPage struct {
	Matches  []contextMatch `json:"matches"`
	Next     *string        `json:"next_cursor"`
	Total    *int           `json:"total_matches"`
	LeftOut  *int           `json:"left_out"`
	Complete *bool          `json:"count_complete"`
}

func loopSearch(t *testing.T, workspace string, loop bool, args map[string]any) (string, error) {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return tools.BoundWorkspaceForTest(t, tools.Executor{Workspace: workspace, LoopTools: loop}).Execute(t.Context(),
		provider.ToolCall{Name: "search", Arguments: raw})
}

func countedSearch(t *testing.T, workspace string, args map[string]any) countedPage {
	t.Helper()
	out, err := loopSearch(t, workspace, true, args)
	var page countedPage
	if err != nil || json.Unmarshal([]byte(out), &page) != nil {
		t.Fatalf("search %v: %v %q", args, err, out)
	}
	return page
}

func TestSearchContextLinesAroundEachMatch(t *testing.T) {
	workspace := searchWorkspace(t, map[string]string{"a.txt": "one\ntwo\nhit 3\nfour\nfive\nsix\nseven\nhit 8\nhit 9\nten\n"})
	page := countedSearch(t, workspace, map[string]any{"path": ".", "pattern": "hit", "context_lines": 2, "limit": 100})
	want := []contextMatch{
		{"a.txt", 3, []string{"one", "two"}, []string{"four", "five"}},
		{"a.txt", 8, []string{"six", "seven"}, []string{"hit 9", "ten"}},
		{"a.txt", 9, []string{"seven", "hit 8"}, []string{"ten"}},
	}
	if !slices.EqualFunc(page.Matches, want, func(a, b contextMatch) bool {
		return a.Path == b.Path && a.Line == b.Line && slices.Equal(a.Before, b.Before) && slices.Equal(a.After, b.After)
	}) {
		t.Fatalf("matches %+v", page.Matches)
	}
	if *page.Total != 3 || *page.LeftOut != 0 || !*page.Complete || page.Next != nil {
		t.Fatalf("counts %d/%d complete %t next %v", *page.Total, *page.LeftOut, *page.Complete, page.Next)
	}
	out, err := loopSearch(t, workspace, true, map[string]any{"path": ".", "pattern": "hit", "context_lines": 1})
	lines := strings.Split(out, "\n")
	wantLines := []string{"a.txt-2-two", "a.txt:3:hit 3", "a.txt-4-four", "--", "a.txt-7-seven", "a.txt:8:hit 8", "a.txt:9:hit 9", "a.txt-10-ten"}
	if err != nil || len(lines) != len(wantLines)+1 || !slices.Equal(lines[:len(wantLines)], wantLines) {
		t.Fatalf("text result %q, %v", out, err)
	}
}

func TestSearchCountsMatchesInAllAndLeftOut(t *testing.T) {
	workspace := searchWorkspace(t, map[string]string{"a.txt": "hit\nx\nhit\n", "b.txt": strings.Repeat("hit\n", 5)})
	page := countedSearch(t, workspace, map[string]any{"path": ".", "pattern": "hit", "context_lines": 0, "limit": 2})
	if len(page.Matches) != 2 || page.Matches[0].Before != nil || page.Matches[1].After != nil ||
		*page.Total != 7 || *page.LeftOut != 5 || !*page.Complete || page.Next == nil {
		t.Fatalf("page %+v total %d left %d", page.Matches, *page.Total, *page.LeftOut)
	}
	next := countedSearch(t, workspace, map[string]any{"path": ".", "pattern": "hit", "context_lines": 0, "limit": 2, "cursor": *page.Next})
	if len(next.Matches) != 2 || next.Matches[0].Path != "b.txt" || next.Matches[0].Line != 1 || *next.Total != 5 || *next.LeftOut != 3 {
		t.Fatalf("next page %+v total %d left %d", next.Matches, *next.Total, *next.LeftOut)
	}
}

func TestSearchCountStopsAtTheScanBudget(t *testing.T) {
	files := map[string]string{}
	for i := range 300 {
		files[fmt.Sprintf("f%03d.txt", i)] = "hit\n"
	}
	page := countedSearch(t, searchWorkspace(t, files), map[string]any{"path": ".", "pattern": "hit", "context_lines": 0, "limit": 1})
	if len(page.Matches) != 1 || *page.Total != 256 || *page.LeftOut != 255 || *page.Complete || page.Next == nil {
		t.Fatalf("total %d left %d complete %t", *page.Total, *page.LeftOut, *page.Complete)
	}
}

func TestSearchWithoutLoopKeepsItsArgumentsAndResult(t *testing.T) {
	workspace := searchWorkspace(t, map[string]string{"a.txt": "one\nhit\n"})
	if _, err := loopSearch(t, workspace, false, map[string]any{"path": ".", "pattern": "hit", "context_lines": 1}); !errors.Is(err, tools.ErrArguments) {
		t.Fatalf("context_lines outside a loop: %v", err)
	}
	for _, loop := range []bool{false, true} {
		out, err := loopSearch(t, workspace, loop, map[string]any{"path": ".", "pattern": "hit", "limit": 5})
		if err != nil || strings.Contains(out, "total_matches") || strings.Contains(out, "context_before") {
			t.Fatalf("loop %t without context_lines: %q, %v", loop, out, err)
		}
	}
	if _, err := loopSearch(t, workspace, true, map[string]any{"path": ".", "pattern": "hit", "context_lines": 6}); !errors.Is(err, tools.ErrArguments) {
		t.Fatalf("context_lines 6: %v", err)
	}
}
