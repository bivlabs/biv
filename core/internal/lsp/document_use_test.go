package lsp

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func documentUseQuery(t *testing.T, f fixture, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte(originalText), 0o600); err != nil {
		t.Fatal(err)
	}
	request := definitionRequest()
	request.Path = name
	if _, err := f.m.Query(boundedTestContext(t), f.server.ID, request); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

func documentUseOpen(t *testing.T, f fixture) []string {
	t.Helper()
	s, err := f.m.find(f.server.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var paths []string
	for _, d := range s.docs {
		paths = append(paths, d.path)
	}
	slices.Sort(paths)
	return paths
}

func TestCloseDocumentsSinceClosesWhatWasOpenedAfterTheMark(t *testing.T) {
	f := startFixture(t, "full")
	documentUseQuery(t, f, "main.go")
	mark := f.m.MarkDocuments(f.dir)
	for _, name := range []string{"x1.go", "x2.go", "main.go"} {
		documentUseQuery(t, f, name)
	}
	if got := documentUseOpen(t, f); !slices.Equal(got, []string{"main.go", "x1.go", "x2.go"}) {
		t.Fatalf("open before closing: %v", got)
	}
	f.m.CloseDocumentsSince(t.Context(), mark)
	if got := documentUseOpen(t, f); !slices.Equal(got, []string{"main.go"}) {
		t.Fatalf("open after closing: %v", got)
	}
	documentUseQuery(t, f, "x1.go")
	if got := documentUseOpen(t, f); !slices.Equal(got, []string{"main.go", "x1.go"}) {
		t.Fatalf("open after a new query: %v", got)
	}
}
