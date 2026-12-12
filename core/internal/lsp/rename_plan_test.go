package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type renamePlanAnswers struct {
	symbols       string
	loading, fail string
}

func renamePlanSource(language, uri string, a renamePlanAnswers) renameSource {
	location := fmt.Sprintf(`{"uri":%q,"range":{"start":{"line":2,"character":4},"end":{"line":2,"character":7}}}`, uri)
	return renameSource{path: "pkg/a.go", language: language, serves: func(string) bool { return true },
		query: func(_ context.Context, q QueryRequest) (Result, error) {
			if q.Method == a.fail {
				return Result{}, errors.New("the server went away")
			}
			result := Result{ServerID: language, Loading: q.Method == a.loading}
			switch q.Method {
			case "symbols":
				result.Payload = json.RawMessage(strings.ReplaceAll(a.symbols, "LOCATION", location))
			case "references":
				result.Payload = json.RawMessage("[" + location + "]")
			case "rename":
				result.Candidates = []EditCandidate{{Available: true, Files: []EditFile{{Path: "pkg/a.go"}}}}
			}
			return result, nil
		}}
}

func TestRenamePlanRefusesWhatAServerCouldNotSee(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "pkg"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pkg", "a.go"), []byte("package pkg\n\nvar Old = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	canonical, err := filepathCanonical(dir)
	if err != nil {
		t.Fatal(err)
	}
	uri := fileURI(filepath.Join(canonical, "pkg", "a.go"))
	one, none := `[{"name":"Old","kind":13,"location":LOCATION}]`, `[]`
	for _, tc := range []struct {
		name     string
		a, b     renamePlanAnswers
		state    string
		language string
	}{
		{"both answer", renamePlanAnswers{symbols: one}, renamePlanAnswers{symbols: none}, "", ""},
		{"the other is loading", renamePlanAnswers{symbols: one}, renamePlanAnswers{symbols: none, loading: "symbols"}, RenameRefused, "Lang-B"},
		{"the other failed", renamePlanAnswers{symbols: one}, renamePlanAnswers{fail: "symbols"}, RenameRefused, "Lang-B"},
		{"found nowhere while the other failed", renamePlanAnswers{symbols: none}, renamePlanAnswers{fail: "symbols"}, RenameRefused, "Lang-B"},
		{"references while loading", renamePlanAnswers{symbols: one, loading: "references"}, renamePlanAnswers{symbols: none}, RenameRefused, "Lang-A"},
		{"rename while loading", renamePlanAnswers{symbols: one, loading: "rename"}, renamePlanAnswers{symbols: none}, RenameRefused, "Lang-A"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sources := []renameSource{renamePlanSource("Lang-A", uri, tc.a), renamePlanSource("Lang-B", uri, tc.b)}
			plan, err := renamePlan(boundedTestContext(t), dir, map[string]string{".go": "pkg/a.go"}, sources,
				RenameRequest{Name: "Old", NewName: "Next"})
			if err != nil || plan.State != tc.state || !strings.Contains(plan.Reason, tc.language) {
				t.Fatalf("plan %+v %v", plan, err)
			}
			if tc.state == "" && (plan.ServerID != "Lang-A" || !plan.Candidate.Available) {
				t.Fatalf("plan %+v", plan)
			}
		})
	}
}

func TestRenameNamePositionIsAWholeWord(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{"a.py": "async def sync(x):\n", "b.go": "var Olds, Old = 1, 2\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	files, err := openAnswerFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer files.root.Close()
	for _, tc := range []struct {
		path        string
		start, want position
		bare        string
	}{
		{"a.py", position{0, 0}, position{0, 10}, "sync"},
		{"b.go", position{0, 4}, position{0, 10}, "Old"},
	} {
		if got := files.namePosition(tc.path, tc.start, tc.bare); got != tc.want {
			t.Errorf("%s: %+v, want %+v", tc.path, got, tc.want)
		}
	}
}
