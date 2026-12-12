package evidence

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestIncompleteInventoryIdentityBeyondJournalDetail(t *testing.T) {
	ws, store := t.TempDir(), t.TempDir()
	scope := Scope{Paths: []string{"."}, GraphPlan: &GraphPlan{RequiredInputs: []string{}}}
	for i := range 260 {
		put(t, ws, fmt.Sprintf("rows/%d/%03d", i/130, i), nil)
	}
	put(t, ws, "z", []byte("one"))
	if err := os.Symlink("../outside", filepath.Join(ws, "bad-a")); err != nil {
		t.Fatal(err)
	}
	capture := func() Observation {
		t.Helper()
		o, err := CaptureStored(t.Context(), ws, scope, false, store)
		if err != nil || o.Complete || len(o.Entries) != MaxEntries || len(o.Problems) != 1 {
			t.Fatalf("expected bounded incomplete capture, rows=%d problems=%v: %v", len(o.Entries), o.Problems, err)
		}
		return o
	}
	a := capture()
	if err := os.Rename(filepath.Join(ws, "bad-a"), filepath.Join(ws, "bad-b")); err != nil {
		t.Fatal(err)
	}
	b := capture()
	put(t, ws, "z", []byte("two"))
	c := capture()
	if !reflect.DeepEqual(a.Entries, b.Entries) || !reflect.DeepEqual(b.Entries, c.Entries) {
		t.Fatal("fixture change leaked into retained detail")
	}
	ak := a.AdmissionFailure()
	bk := b.AdmissionFailure()
	ck := c.AdmissionFailure()
	if ak == bk {
		t.Error("changed failure path with no entry did not change identity")
	}
	if bk == ck {
		t.Error("changed observed file outside journal detail did not change identity")
	}
}

func TestStoredInventoryBindsFullSourceSeparatelyFromGeneratedTree(t *testing.T) {
	ws, store := t.TempDir(), t.TempDir()
	template := Scope{Paths: []string{"."}, GraphPlan: &GraphPlan{RequiredInputs: []string{"pkg"}, ArtifactPaths: []string{"pkg/.build"}}}
	scope, err := Resolve(template, []string{"pkg/dep"}, []string{"doc"}, false)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(template)
	if err != nil {
		t.Fatal(err)
	}
	if scope.TemplateSHA256 != digest(raw) || !reflect.DeepEqual(scope.GraphPlan, template.GraphPlan) || !slices.Equal(scope.Paths, []string{"doc", "pkg", "pkg/dep"}) {
		t.Fatal(scope)
	}
	for i := range 300 {
		put(t, ws, fmt.Sprintf("pkg/f%03d", i), nil)
	}
	big := bytes.Repeat([]byte("x"), MaxFileBytes+1)
	put(t, ws, "pkg/dep", big)
	put(t, ws, ".dev/unrelated", make([]byte, 16<<20))
	put(t, ws, "pkg/.git/config", []byte("tracked by evidence"))
	if err := os.Symlink("dep", filepath.Join(ws, "pkg/link")); err != nil {
		t.Fatal(err)
	}
	get := func(contents bool) Observation {
		t.Helper()
		o, err := CaptureStored(t.Context(), ws, scope, contents, store)
		if err != nil || !o.Complete {
			t.Fatalf("capture %v %v", err, o.Problems)
		}
		return o
	}
	a := get(true)
	put(t, ws, "pkg/.build/output", make([]byte, 16<<20))
	b := get(false)
	if a.SHA256 != b.SHA256 || a.Artifacts.SHA256 == b.Artifacts.SHA256 || a.Manifest.Count < 305 || len(a.Entries) > MaxEntries {
		t.Fatalf("bad inventories: %v %v", a.Manifest, b.Manifest)
	}
	if d := indexEntries(a)["pkg/dep"]; d.ContentState != "hash_only" || d.SHA256 != digest(big) {
		t.Fatal(d.Path, d.ContentState)
	}
	last, err := ReadManifest(t.Context(), store, *a.Manifest, a.Manifest.Count-1, 1)
	if err != nil || len(last) != 1 || last[0].LinkTarget != "dep" {
		t.Fatal(last, err)
	}
	oldRows, err := readManifest(t.Context(), store, *a.Manifest, 0, a.Manifest.Count)
	if err != nil || !slices.ContainsFunc(oldRows, func(e Entry) bool { return e.Path == "pkg/.git/config" }) {
		t.Fatal("missing .git input", err)
	}
	big[len(big)-1] = 'y'
	put(t, ws, "pkg/dep", big)
	put(t, ws, "pkg/f299", []byte("new"))
	c := get(true)
	d, err := CompareStored(t.Context(), store, a, c)
	if err != nil || d.Incomplete || len(d.Changes) != 2 || !d.Changes[0].TextUnavailable || d.Changes[1].Path != "pkg/f299" || c.SHA256 == a.SHA256 {
		t.Fatalf("late or hash-only changes lost: %+v %v", d, err)
	}
	lastOld, err := readManifest(t.Context(), store, *a.Manifest, 0, a.Manifest.Count)
	if err != nil || !reflect.DeepEqual(oldRows, lastOld) {
		t.Fatal("reading a historical manifest consulted current files", err)
	}
	if err := os.WriteFile(filepath.Join(store, a.Manifest.SHA256), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadManifest(t.Context(), store, *a.Manifest, 0, 1); !errors.Is(err, ErrUnstable) {
		t.Fatal("unverified historical page", err)
	}
	if err := os.Symlink("../../outside", filepath.Join(ws, "pkg/bad")); err != nil {
		t.Fatal(err)
	}
	bad, err := CaptureStored(t.Context(), ws, scope, true, store)
	if err != nil || bad.Complete || bad.SHA256 != "" {
		t.Fatalf("escaped link: %v %v", bad.Complete, err)
	}
}

func put(t *testing.T, workspace, name string, data []byte) {
	t.Helper()
	target := filepath.Join(workspace, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func capture(t *testing.T, workspace string, scope Scope, contents bool) Observation {
	t.Helper()
	obs, err := Capture(t.Context(), workspace, scope, contents)
	if err != nil || !obs.Complete || obs.SHA256 == "" || len(obs.Problems) != 0 {
		t.Fatalf("capture failed: err=%v observation=%+v", err, obs)
	}
	return obs
}

func TestNormalizeRejectsUnsafePathsAndCopiesCanonicalLists(t *testing.T) {
	for _, name := range []string{"", "/tmp", "..", "../a", "a/../b", "a//b", "./a", "a/", `a\b`, "C:/a", "https://x", "a\x00b", "\xff", strings.Repeat("x", MaxPathBytes+1)} {
		for _, scope := range []Scope{{Paths: []string{name}}, {Paths: []string{"."}, Exclude: []string{name}}} {
			if _, err := Normalize(scope); !errors.Is(err, ErrScope) {
				t.Errorf("accepted %#v: %v", scope, err)
			}
		}
	}
	for _, scope := range []Scope{{}, {Paths: make([]string, 33)}, {Paths: []string{"."}, Exclude: make([]string, 33)}} {
		if _, err := Normalize(scope); !errors.Is(err, ErrScope) {
			t.Errorf("accepted invalid list: %v", err)
		}
	}
	input := Scope{Paths: []string{"z", ".", "z", "a"}, Exclude: []string{"z/x", "literal*", "z/x"}}
	normalized, err := Normalize(input)
	if err != nil || !reflect.DeepEqual(normalized, Scope{Paths: []string{".", "a", "z"}, Exclude: []string{"literal*", "z/x"}}) {
		t.Fatalf("normalize: %+v %v", normalized, err)
	}
	normalized.Paths[0] = "changed"
	if input.Paths[0] != "z" {
		t.Fatal("Normalize mutated its input")
	}
	if _, err := Normalize(Scope{Paths: []string{strings.Repeat("x", MaxPathBytes)}}); err != nil {
		t.Fatalf("rejected path at byte limit: %v", err)
	}
}

func TestCaptureHashesStableContentIndependentOfRetentionAndTimestamp(t *testing.T) {
	workspace := t.TempDir()
	put(t, workspace, "src/a", []byte("already edited by the user\n"))
	put(t, workspace, ".gitignore", []byte("ignored\n"))
	put(t, workspace, "ignored", []byte("included\n"))
	put(t, workspace, ".git/config", []byte("ordinary data\n"))
	put(t, workspace, "empty", nil)
	scope := Scope{Paths: []string{".", "src/a", "."}}

	full := capture(t, workspace, scope, true)
	metadata := capture(t, workspace, scope, false)
	if full.SHA256 != metadata.SHA256 {
		t.Fatal("retention changed state identity")
	}
	names := make([]string, 0, len(full.Entries))
	for _, entry := range full.Entries {
		names = append(names, entry.Path)
		if entry.Kind == "file" && entry.SHA256 != digest(entry.Content) {
			t.Errorf("file content/hash mismatch: %s", entry.Path)
		}
	}
	want := []string{".", ".git", ".git/config", ".gitignore", "empty", "ignored", "src", "src/a"}
	if !slices.Equal(names, want) {
		t.Fatalf("implicit exclusion or duplicate: %v", names)
	}
	for _, entry := range metadata.Entries {
		if entry.Content != nil {
			t.Fatal("metadata capture retained content")
		}
	}
	full.CapturedAt = time.Time{}
	hash, err := stateHash(full)
	if err != nil || hash != metadata.SHA256 {
		t.Fatalf("timestamp affected identity: %s %v", hash, err)
	}
	canonical, err := filepath.EvalSymlinks(workspace)
	if err != nil || full.Workspace != canonical {
		t.Fatalf("workspace not canonical: %s %v", full.Workspace, err)
	}
	raw, err := json.Marshal(full)
	if err != nil {
		t.Fatal(err)
	}
	var roundTrip Observation
	if err := json.Unmarshal(raw, &roundTrip); err != nil {
		t.Fatal(err)
	}
	if diff := Diff(full, roundTrip); diff.Incomplete || len(diff.Changes) != 0 {
		t.Fatalf("wire roundtrip changed evidence: %+v", diff)
	}
}

func TestCaptureLiteralExclusionsAndStableMissingPaths(t *testing.T) {
	workspace := t.TempDir()
	put(t, workspace, "skip/a", []byte("excluded"))
	put(t, workspace, "skip-more/a", []byte("included"))
	put(t, workspace, "literal*", []byte("excluded"))
	put(t, workspace, "literal-one", []byte("included"))
	scope := Scope{Paths: []string{".", "not-yet/deep/file"}, Exclude: []string{"skip", "literal*"}}
	obs := capture(t, workspace, scope, true)
	var names []string
	for _, entry := range obs.Entries {
		names = append(names, entry.Path)
		if entry.Path == "not-yet/deep/file" && (entry.Kind != "missing" || entry.SHA256 != "") {
			t.Fatalf("bad missing entry: %+v", entry)
		}
	}
	if !slices.Equal(names, []string{".", "literal-one", "not-yet/deep/file", "skip-more", "skip-more/a"}) {
		t.Fatalf("wrong literal exclusions/missing: %v", names)
	}
	put(t, workspace, "skip/a", []byte("different excluded content"))
	after := capture(t, workspace, scope, true)
	if obs.SHA256 != after.SHA256 {
		t.Fatal("excluded content affected hash")
	}
}

func TestCaptureCancellationAndInvalidWorkspaceNeverHaveFullHash(t *testing.T) {
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	expired, stop := context.WithDeadline(t.Context(), time.Unix(1, 0))
	defer stop()
	for _, tc := range []struct {
		ctx  context.Context
		want error
	}{{cancelled, context.Canceled}, {expired, context.DeadlineExceeded}} {
		obs, err := Capture(tc.ctx, t.TempDir(), Scope{Paths: []string{"."}}, true)
		if !errors.Is(err, tc.want) || obs.Complete || obs.SHA256 != "" || len(obs.Problems) == 0 {
			t.Fatalf("false cancelled observation: %+v %v", obs, err)
		}
	}
	obs, err := Capture(t.Context(), filepath.Join(t.TempDir(), "absent"), Scope{Paths: []string{"."}}, false)
	if err == nil || obs.Complete || obs.SHA256 != "" {
		t.Fatalf("false workspace observation: %+v %v", obs, err)
	}
}
