package evidence

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestDiffUsesActualUserBaselineAndReportsEveryChangeKind(t *testing.T) {
	workspace := t.TempDir()
	put(t, workspace, "edited", []byte("user's old changes\n"))
	put(t, workspace, "untouched", []byte("existing user changes stay\n"))
	put(t, workspace, "deleted", []byte("gone\n"))
	put(t, workspace, "binary", []byte{0, 1})
	put(t, workspace, "invalid-utf8", []byte{0xff})
	put(t, workspace, "mode", []byte("same content\n"))
	put(t, workspace, "type/child", []byte("child\n"))
	scope := Scope{Paths: []string{".", "added"}}
	before := capture(t, workspace, scope, true)
	put(t, workspace, "edited", []byte("user's old changes\nnew work\n"))
	put(t, workspace, "added", []byte("new\n"))
	put(t, workspace, "binary", []byte{0, 2})
	put(t, workspace, "invalid-utf8", []byte{0xfe})
	if err := os.Remove(filepath.Join(workspace, "deleted")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(workspace, "mode"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(workspace, "type")); err != nil {
		t.Fatal(err)
	}
	put(t, workspace, "type", []byte("now a file\n"))
	after := capture(t, workspace, scope, true)

	result := Diff(before, after)
	if result.Incomplete || result.Truncated {
		t.Fatalf("complete comparison flagged: %+v", result)
	}
	var names []string
	for _, change := range result.Changes {
		names = append(names, change.Path)
		switch change.Path {
		case "added":
			if change.Kind != "added" || change.Before != nil || !strings.Contains(change.Diff, "+new\n") {
				t.Fatalf("bad addition: %+v", change)
			}
		case "deleted", "type/child":
			if change.Kind != "deleted" || change.After != nil || !strings.Contains(change.Diff, "+++ /dev/null") {
				t.Fatalf("bad deletion: %+v", change)
			}
		case "edited":
			if change.Kind != "modified" || !strings.Contains(change.Diff, " user's old changes\n") || !strings.Contains(change.Diff, "+new work\n") {
				t.Fatalf("wrong baseline: %+v", change)
			}
		case "binary", "invalid-utf8":
			if !change.Binary || !strings.Contains(change.Diff, "Binary files") {
				t.Fatalf("missing binary marker: %+v", change)
			}
		case "mode":
			if !change.ModeChanged || change.ContentChanged || change.TypeChanged || change.Diff != "" {
				t.Fatalf("bad mode change: %+v", change)
			}
		case "type":
			if !change.TypeChanged || !change.ContentChanged || change.Before.Kind != "directory" || change.After.Kind != "file" {
				t.Fatalf("bad type change: %+v", change)
			}
		}
		if change.Before != nil && len(change.Before.Content) != 0 || change.After != nil && len(change.After.Content) != 0 {
			t.Fatal("comparison duplicated file contents")
		}
	}
	want := []string{"added", "binary", "deleted", "edited", "invalid-utf8", "mode", "type", "type/child"}
	if !slices.Equal(names, want) {
		t.Fatalf("wrong changes: %v", names)
	}
}

func TestDiffIncompleteObservationsNeverInventDeletions(t *testing.T) {
	workspace := t.TempDir()
	put(t, workspace, "file", []byte("before"))
	scope := Scope{Paths: []string{"."}}
	before := capture(t, workspace, scope, true)
	after := before
	after.Complete, after.SHA256, after.Entries = false, "", nil
	after.Problems = []string{"unreadable"}
	result := Diff(before, after)
	if !result.Incomplete || len(result.Changes) != 0 || len(result.Problems) != 1 {
		t.Fatalf("invented absence: %+v", result)
	}
	reverse := Diff(after, before)
	if !reverse.Incomplete || len(reverse.Changes) != 0 {
		t.Fatalf("invented addition: %+v", reverse)
	}
	after.Scope = Scope{Paths: []string{"file"}}
	if result := Diff(before, after); !result.Incomplete || len(result.Changes) != 0 {
		t.Fatalf("compared mismatched scopes: %+v", result)
	}
}

func TestDiffRequiresRetainedContentWithoutMislabelingBinary(t *testing.T) {
	workspace := t.TempDir()
	put(t, workspace, "file", []byte("old\n"))
	scope := Scope{Paths: []string{"."}}
	before := capture(t, workspace, scope, false)
	put(t, workspace, "file", []byte("new\n"))
	after := capture(t, workspace, scope, false)
	result := Diff(before, after)
	if !result.Incomplete || len(result.Changes) != 1 || !result.Changes[0].Incomplete ||
		result.Changes[0].Binary || result.Changes[0].Diff != "" {
		t.Fatalf("fabricated text/binary evidence: %+v", result)
	}
}

func TestDiffBoundsCombinedTextAndPreservesUTF8(t *testing.T) {
	workspace := t.TempDir()
	for _, name := range []string{"a", "b"} {
		put(t, workspace, name, bytes.Repeat([]byte("old line\n"), 16000))
	}
	scope := Scope{Paths: []string{"."}}
	before := capture(t, workspace, scope, true)
	for _, name := range []string{"a", "b"} {
		put(t, workspace, name, bytes.Repeat([]byte("\uc0c8 \ub0b4\uc6a9\n"), 16000))
	}
	after := capture(t, workspace, scope, true)
	result := Diff(before, after)
	if !result.Truncated || result.Incomplete || len(result.Changes) != 2 {
		t.Fatalf("wrong bounded comparison: count=%d incomplete=%v truncated=%v", len(result.Changes), result.Incomplete, result.Truncated)
	}
	total := 0
	for _, change := range result.Changes {
		total += len(change.Diff)
		if !change.Truncated || !utf8.ValidString(change.Diff) {
			t.Fatal("unmarked truncation or split UTF-8")
		}
	}
	if total > MaxDiffBytes || total == 0 {
		t.Fatalf("combined diff length: %d", total)
	}
}

func TestUnifiedPreservesFinalNewlineAndInsertionRanges(t *testing.T) {
	for _, tc := range []struct {
		old, current           string
		header, removed, added string
	}{
		{"line", "line\n", "@@ -1,1 +1,1 @@", "-line\n\\ No newline at end of file\n", "+line\n"},
		{"", "first\n", "@@ -0,0 +1,1 @@", "", "+first\n"},
		{"first\n", "", "@@ -1,1 +0,0 @@", "-first\n", ""},
		{"a\nb\nc\nd\ne\n", "a\nb\nc\nd\nx\ne\n", "@@ -2,4 +2,5 @@", "", "+x\n"},
	} {
		old := Entry{Path: "file", Kind: "file", Content: []byte(tc.old)}
		current := Entry{Path: "file", Kind: "file", Content: []byte(tc.current)}
		text, truncated := unified(old, current, MaxDiffBytes)
		if truncated || !strings.Contains(text, tc.header) || !strings.Contains(text, tc.removed) || !strings.Contains(text, tc.added) {
			t.Fatalf("wrong unified hunk for %q -> %q: %q", tc.old, tc.current, text)
		}
	}
}
