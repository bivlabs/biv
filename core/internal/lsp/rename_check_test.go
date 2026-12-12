package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestRenameCompareBlamesOnlyWhatIsNew(t *testing.T) {
	for _, tc := range []struct {
		name          string
		before, after []renameError
		newly         []renameError
		unsure        []int
	}{
		{"a new error", nil, []renameError{{3, "undefined: Old (x)"}}, []renameError{{3, "undefined: Old (x)"}}, nil},
		{"an old error stays", []renameError{{4, "undefined: Gone"}}, []renameError{{4, "undefined: Gone"}}, nil, nil},
		{"the old name in an old error reads as the new one", []renameError{{2, "Old declared and not used"}},
			[]renameError{{2, "Next declared and not used"}}, nil, nil},
		{"counted, not deduplicated", []renameError{{5, "dup"}, {5, "dup"}},
			[]renameError{{5, "dup"}, {5, "dup"}, {5, "dup"}}, []renameError{{5, "dup"}}, nil},
		{"the same spot with another message", []renameError{{4, "undefined: Gone"}},
			[]renameError{{4, "undefined: Gone, Old"}}, nil, []int{4}},
		{"the same message on another line", []renameError{{4, "x"}}, []renameError{{6, "x"}}, nil, []int{6}},
		{"an old error gone and a new one elsewhere", []renameError{{4, "a"}}, []renameError{{9, "b"}}, []renameError{{9, "b"}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			newly, unsure := renameCompare(tc.before, tc.after, "Old", "Next")
			if !slices.Equal(newly, tc.newly) || !slices.Equal(unsure, tc.unsure) {
				t.Fatalf("newly %v unsure %v, want %v %v", newly, unsure, tc.newly, tc.unsure)
			}
		})
	}
}

func TestRenameErrorsKeepErrorsByLineAlone(t *testing.T) {
	payload := `{"items":[` +
		`{"range":{"start":{"line":2,"character":1},"end":{"line":2,"character":4}},"severity":1,"message":"e","source":"s"},` +
		`{"range":{"start":{"line":2,"character":9},"end":{"line":2,"character":12}},"severity":1,"message":"e","source":"s"},` +
		`{"range":{"start":{"line":3,"character":0},"end":{"line":3,"character":1}},"message":"no severity"},` +
		`{"range":{"start":{"line":4,"character":0},"end":{"line":4,"character":1}},"severity":2,"message":"a warning"}]}`
	errs, err := renameErrors(Result{URI: "file:///w/a.go", Payload: json.RawMessage(payload)})
	want := []renameError{{3, "e (s)"}, {3, "e (s)"}, {4, "no severity"}}
	if err != nil || !slices.Equal(errs, want) {
		t.Fatalf("errors %v %v, want %v", errs, err, want)
	}
}

func TestRenameCheckFilesAreTheChangedOnesAndTheirFolders(t *testing.T) {
	f := startFixture(t, "pull")
	for _, name := range []string{"pkg/b.go", "pkg/a.go", "pkg/c.txt", "pkg/.hidden.go", "other/d.go"} {
		renameWriteFile(t, f.dir, name)
	}
	plan := func(changed []EditFile, captured ...string) Renaming {
		p := Renaming{ServerID: f.server.ID, Candidate: EditCandidate{Files: changed}}
		for _, path := range captured {
			p.Documents = append(p.Documents, DocumentSnapshot{Path: path})
		}
		return p
	}
	paths, unchecked := renameCheckFiles(f.m, f.dir, plan([]EditFile{{Path: "pkg/b.go"}}, "pkg/b.go"))
	if !slices.Equal(paths, []string{"pkg/b.go", "pkg/a.go"}) || len(unchecked) != 0 {
		t.Fatalf("paths %v unchecked %v", paths, unchecked)
	}
	var many []EditFile
	for i := range maxDiagnosed + 1 {
		many = append(many, EditFile{Path: fmt.Sprintf("many/f%02d.go", i)})
	}
	paths, unchecked = renameCheckFiles(f.m, f.dir, plan(many))
	if len(paths) != maxDiagnosed || !slices.Equal(unchecked, []string{"many/f32.go"}) {
		t.Fatalf("paths %d unchecked %v", len(paths), unchecked)
	}
}

func TestRenameCheckFilesKeepRoomForTheCapturedDocuments(t *testing.T) {
	f := startFixture(t, "pull")
	for _, name := range []string{"pkg/a.go", "pkg/b.go", "pkg/c.go", "pkg/d.go"} {
		renameWriteFile(t, f.dir, name)
	}
	plan := Renaming{ServerID: f.server.ID, Candidate: EditCandidate{Files: []EditFile{{Path: "pkg/b.go"}}},
		Documents: []DocumentSnapshot{{Path: "pkg/b.go"}, {Path: "pkg/c.go"}}}
	for i := len(plan.Documents); i < maxDocuments-1; i++ {
		plan.Documents = append(plan.Documents, DocumentSnapshot{Path: fmt.Sprintf("other/f%02d.go", i)})
	}
	paths, unchecked := renameCheckFiles(f.m, f.dir, plan)
	if !slices.Equal(paths, []string{"pkg/b.go", "pkg/a.go", "pkg/c.go"}) || len(unchecked) != 0 {
		t.Fatalf("paths %v unchecked %v", paths, unchecked)
	}
}

func TestRenameCheckAsksAPushServerAgainAfterTheWrite(t *testing.T) {
	f := startFixture(t, "push")
	check := NewCodeMap(f.m, CodeMapConfig{}).RenameBaseline(boundedTestContext(t), f.dir, Renaming{ServerID: f.server.ID,
		Candidate: EditCandidate{Files: []EditFile{{Path: "main.go"}}}}, RenameRequest{Name: "target", NewName: "aim"})
	broken, unchecked := check.After(boundedTestContext(t))
	if len(broken) != 0 || len(unchecked) != 0 {
		t.Fatalf("broken %v unchecked %v", broken, unchecked)
	}
	s, err := f.m.find(f.server.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	version := s.docs[fileURI(filepath.Join(s.workspace, "main.go"))].version
	s.mu.Unlock()
	if version != 2 {
		t.Fatalf("document version %d, want 2", version)
	}
}

func TestRenameCheckLeavesUncheckedWhatTheServerDoesNotAnswer(t *testing.T) {
	for _, mode := range []string{"pull-silent", "pull-late"} {
		t.Run(mode, func(t *testing.T) {
			f := startFixture(t, mode)
			plan := Renaming{ServerID: f.server.ID, Candidate: EditCandidate{Files: []EditFile{{Path: "main.go"}}}}
			request := RenameRequest{Name: "target", NewName: "aim"}
			ctx, cancel := context.WithCancel(boundedTestContext(t))
			defer cancel()
			type outcome struct {
				broken    []RenameBreak
				unchecked []string
			}
			done := make(chan outcome, 1)
			go func() {
				check := NewCodeMap(f.m, CodeMapConfig{}).RenameBaseline(ctx, f.dir, plan, request)
				broken, unchecked := check.After(ctx)
				done <- outcome{broken, unchecked}
			}()
			if event := controlEvent(t, f.control); event != "diagnostic" {
				t.Fatal(event)
			}
			cancel()
			got := <-done
			if len(got.broken) != 0 || !slices.Equal(got.unchecked, []string{"main.go"}) {
				t.Fatalf("broken %v unchecked %v", got.broken, got.unchecked)
			}
		})
	}
}

func renameWriteFile(t *testing.T, dir, name string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("package p\n"), 0600); err != nil {
		t.Fatal(err)
	}
}
