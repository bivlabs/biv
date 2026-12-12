package tools_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func workspaceCall(t *testing.T, dir, tool string, args map[string]any) (string, error) {
	t.Helper()
	b, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return tools.BoundWorkspaceForTest(t, tools.Executor{Workspace: dir}).Execute(t.Context(), provider.ToolCall{Name: tool, Arguments: b})
}
func pageRead[T any](t *testing.T, dir, tool string, args map[string]any) T {
	t.Helper()
	out, err := workspaceCall(t, dir, tool, args)
	var page T
	if err != nil {
		t.Fatal(err)
	}
	if len(out) > 1<<20 {
		t.Fatalf("oversized %s response: %d", tool, len(out))
	}
	if err = json.Unmarshal([]byte(out), &page); err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	return page
}
func pageError(t *testing.T, dir, tool string, args map[string]any, reason string) {
	t.Helper()
	out, err := workspaceCall(t, dir, tool, args)
	if err == nil || !strings.Contains(err.Error(), reason) || out != "" {
		t.Fatalf("%s (%v) returned %.120q, %v; expected %s", tool, args, out, err, reason)
	}
}
func putPageFile(t *testing.T, dir, name, data string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

type testRange struct {
	Text, Encoding string
	Hash           string `json:"source_sha256"`
	Offset         int    `json:"offset_bytes"`
	End            int    `json:"end_bytes"`
	Total          int    `json:"total_bytes"`
	EOF            bool
}
type testSearch struct {
	Matches []struct {
		Path    string
		Line    int
		Offset  int    `json:"match_offset_bytes"`
		Hash    string `json:"source_sha256"`
		Preview string
		Cut     bool `json:"preview_truncated"`
	}
	Next    *string `json:"next_cursor"`
	Skipped struct {
		Counts   map[string]int
		Examples []struct{ Path, Reason string }
	}
}

func TestDecodedPagesUseOriginalIdentityAndRecoverMatches(t *testing.T) {
	for _, tc := range []struct{ name, raw, text, enc string }{
		{"utf8", "\xef\xbb\xbfA\r\n\U0001f30dMARK", "A\r\n\U0001f30dMARK", "UTF-8"},
		{"utf16be", "\xfe\xff\x00A\x00\r\x00\n\xd8\x3c\xdf\x0d\x00M\x00A\x00R\x00K", "A\r\n\U0001f30dMARK", "UTF-16"},
		{"cp949", "\xb0\xa1\r\nMARK", "\uac00\r\nMARK", "CP949"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			putPageFile(t, dir, "f", tc.raw)
			want := fmt.Sprintf("%x", sha256.Sum256([]byte(tc.raw)))
			q := pageRead[testSearch](t, dir, "search", map[string]any{"path": "f", "pattern": "MARK", "limit": 1})
			if q.Next != nil || len(q.Matches) != 1 || q.Matches[0].Line != 2 || q.Matches[0].Offset != strings.Index(tc.text, "MARK") || q.Matches[0].Hash != want {
				t.Fatalf("wrong locator: %+v", q)
			}
			for offset := 0; ; {
				page := pageRead[testRange](t, dir, "read_file", map[string]any{"path": "f", "offset_bytes": offset, "limit_bytes": 4, "source_sha256": want})
				if page.End > len(tc.text) || page.End < offset || page.End-offset > 4 || page.Offset != offset || page.Hash != want || page.Total != len(tc.text) || page.Encoding != tc.enc || page.Text != tc.text[offset:page.End] || page.EOF != (page.End == len(tc.text)) {
					t.Fatalf("invalid range: %+v", page)
				}
				if page.EOF {
					break
				}
				if page.End == offset {
					t.Fatal("stalled")
				}
				offset = page.End
			}
			putPageFile(t, dir, "f", strings.Repeat("X", len(tc.raw)))
			pageError(t, dir, "read_file", map[string]any{"path": "f", "offset_bytes": 0, "source_sha256": want}, "stale_source")
		})
	}
}
func TestSearchResumesLongLinesAndPinsActiveSource(t *testing.T) {
	dir := t.TempDir()
	long := strings.Repeat("x", (2<<20)+17) + "MARK"
	putPageFile(t, dir, "f", long+"\nMARK\nMARK")
	args := map[string]any{"path": "f", "pattern": "MARK", "limit": 1}
	first := pageRead[testSearch](t, dir, "search", args)
	if first.Next == nil || len(first.Matches) != 1 {
		t.Fatalf("missing first page: %+v", first)
	}
	hit := first.Matches[0]
	if !hit.Cut || !strings.Contains(hit.Preview, "MARK") || len(hit.Preview) > 4096 || hit.Offset != len(long)-4 {
		t.Fatalf("wrong long line location: %+v", hit)
	}
	r := pageRead[testRange](t, dir, "read_file", map[string]any{"path": "f", "offset_bytes": hit.Offset, "limit_bytes": 4, "source_sha256": hit.Hash})
	if r.Text != "MARK" {
		t.Fatalf("window: %+v", r)
	}
	args["cursor"] = *first.Next
	args["limit"] = 2
	last := pageRead[testSearch](t, dir, "search", args)
	if last.Next != nil || len(last.Matches) != 2 || last.Matches[0].Line != 2 || last.Matches[1].Line != 3 {
		t.Fatalf("continuation: %+v", last)
	}
	args["pattern"] = "different"
	pageError(t, dir, "search", args, "stale_cursor")
	args["pattern"] = "MARK"
	putPageFile(t, dir, "f", "Z"+long[1:]+"\nMARK\nMARK")
	pageError(t, dir, "search", args, "stale_cursor")
}
func TestBoundedRangesAndExplicitSearchSkips(t *testing.T) {
	dir := t.TempDir()
	putPageFile(t, dir, "f", "\U0001f30d")
	for _, arg := range []map[string]any{{"offset_bytes": 1}, {"offset_bytes": -1}, {"limit_bytes": 3}, {"limit_bytes": 1<<20 + 1}, {"offset_bytes": 5}} {
		arg["path"] = "f"
		pageError(t, dir, "read_file", arg, "invalid_range")
	}
	for _, k := range []string{"images", "pages"} {
		a := map[string]any{"path": "f", "offset_bytes": 0}
		if k == "images" {
			a[k] = false
		} else {
			a[k] = ""
		}
		pageError(t, dir, "read_file", a, "cannot be combined")
	}
	r := pageRead[testRange](t, dir, "read_file", map[string]any{"path": "f", "offset_bytes": 4})
	if !r.EOF || r.Text != "" || r.End != 4 {
		t.Fatalf("EOF: %+v", r)
	}
	putPageFile(t, dir, "f", strings.Repeat("<", 1<<20))
	r = pageRead[testRange](t, dir, "read_file", map[string]any{"path": "f", "limit_bytes": 1 << 20})
	if r.End <= 0 || r.Text != strings.Repeat("<", r.End) {
		t.Fatal("escaped range does not progress")
	}
	putPageFile(t, dir, "binary", "A\x00B")
	putPageFile(t, dir, "enc", "plain\xff\xff")
	putPageFile(t, dir, "large", "")
	if err := os.Truncate(filepath.Join(dir, "large"), (64<<20)+1); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0600); err != nil {
		t.Fatal(err)
	}
	for name, reason := range map[string]string{"binary": "unsupported_type", "enc": "unsupported_encoding", "large": "source_too_large", "pipe": "not_regular"} {
		pageError(t, dir, "search", map[string]any{"path": name, "pattern": "absent"}, reason)
	}
	q := pageRead[testSearch](t, dir, "search", map[string]any{"path": ".", "pattern": "absent", "limit": 1})
	if q.Next != nil || len(q.Matches) != 0 || len(q.Skipped.Examples) != 4 {
		t.Fatalf("partial search: %+v", q)
	}
	for _, r := range []string{"unsupported_type", "unsupported_encoding", "source_too_large", "not_regular"} {
		if q.Skipped.Counts[r] != 1 {
			t.Fatalf("lost %s: %+v", r, q)
		}
	}
}
func TestInventoryPagingNoLostNamesAndStaleCursors(t *testing.T) {
	dir := t.TempDir()
	for i := 1000; i >= 0; i-- {
		putPageFile(t, dir, fmt.Sprintf("f%04d", i), "")
	}
	type listing struct {
		Entries []struct{ Name, Kind string }
		Next    *string `json:"next_cursor"`
	}
	args := map[string]any{"path": ".", "limit": 1000}
	first := pageRead[listing](t, dir, "list_files", args)
	if len(first.Entries) != 1000 || first.Next == nil {
		t.Fatal("missing list continuation")
	}
	for i, d := range first.Entries {
		if d.Kind != "file" || d.Name != fmt.Sprintf("f%04d", i) {
			t.Fatalf("order: %d %+v", i, d)
		}
	}
	args["cursor"] = *first.Next
	last := pageRead[listing](t, dir, "list_files", args)
	if last.Next != nil || len(last.Entries) != 1 || last.Entries[0].Name != "f1000" {
		t.Fatalf("bad final page: %+v", last)
	}
	pageError(t, t.TempDir(), "list_files", args, "stale_cursor")
	query := map[string]any{"path": ".", "pattern": "absent", "limit": 1}
	sparse := pageRead[testSearch](t, dir, "search", query)
	if sparse.Next == nil || len(sparse.Matches) != 0 {
		t.Fatal("missing continuation after empty bounded scan")
	}
	query["cursor"] = *sparse.Next
	if err := os.Rename(filepath.Join(dir, "f0500"), filepath.Join(dir, "new")); err != nil {
		t.Fatal(err)
	}
	pageError(t, dir, "list_files", args, "stale_cursor")
	pageError(t, dir, "search", query, "stale_cursor")
}
