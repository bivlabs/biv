package tools_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func TestReadFileArgumentCase(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "note"), []byte("wanted"), 0600); err != nil {
		t.Fatal(err)
	}
	bound := tools.BoundWorkspaceForTest(t, tools.Executor{Workspace: root})
	for _, tc := range []struct{ args, key string }{
		{`{"path":"note"}`, ""},
		{`{"path":"missing","path":"note"}`, ""},
		{`{"PATH":"note"}`, "PATH"},
		{`{"PATH":42}`, "PATH"},
	} {
		got, err := bound.Execute(t.Context(), provider.ToolCall{Name: "read_file", Arguments: []byte(tc.args)})
		if tc.key == "" {
			if err != nil || got != "wanted" {
				t.Errorf("%s: got %q, %v", tc.args, got, err)
			}
		} else if !errors.Is(err, tools.ErrArguments) || err.Error() != fmt.Sprintf(`invalid tool arguments: json: unknown field %q`, tc.key) {
			t.Errorf("%s: got %q, %v", tc.args, got, err)
		}
	}
}

func TestWorkspaceFileOperationsKeepChangesInsideGrantedRoot(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	executor := tools.Executor{Workspace: root, Policy: tools.Policy{Write: true}}
	target := filepath.Join(outside, "private")
	if err := os.WriteFile(target, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"../private", target, "escape/private"} {
		raw, err := json.Marshal(struct {
			Path    string `json:"path"`
			Content string `json:"content"`
		}{path, "changed"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tools.BoundWorkspaceForTest(t, executor).Execute(t.Context(), provider.ToolCall{Name: "write_file", Arguments: raw}); err == nil {
			t.Fatalf("escaped workspace with %q", path)
		}
	}
	content, err := os.ReadFile(target)
	if err != nil || string(content) != "outside" {
		t.Fatalf("outside file changed: %q %v", content, err)
	}
}

func TestWriteFileCreatesMissingFoldersOnlyInsideTheWorkspaceAndScope(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "away")); err != nil {
		t.Fatal(err)
	}
	write := func(policy tools.Policy, path string) error {
		raw, err := json.Marshal(map[string]string{"path": path, "content": path})
		if err != nil {
			t.Fatal(err)
		}
		_, err = tools.BoundWorkspaceForTest(t, tools.Executor{Workspace: root, Policy: policy}).Execute(t.Context(), provider.ToolCall{Name: "write_file", Arguments: raw})
		return err
	}
	unscoped, scoped := tools.Policy{Write: true}, tools.Policy{Write: true, WriteScope: []string{"a"}}
	for _, tc := range []struct {
		policy tools.Policy
		path   string
	}{{unscoped, "x/y/z.txt"}, {scoped, "a/b/c.txt"}, {scoped, "a/b/d/e.txt"}} {
		if err := write(tc.policy, tc.path); err != nil {
			t.Fatalf("writing %s into new folders failed: %v", tc.path, err)
		}
		if data, err := os.ReadFile(filepath.Join(root, tc.path)); err != nil || string(data) != tc.path {
			t.Fatalf("%s was not written: %q %v", tc.path, data, err)
		}
	}
	for _, tc := range []struct {
		policy tools.Policy
		path   string
	}{{unscoped, "../escaped/f.txt"}, {unscoped, filepath.Join(outside, "abs", "f.txt")},
		{unscoped, "away/new/f.txt"}, {scoped, "away/new/f.txt"}, {scoped, "b/new/f.txt"}} {
		if err := write(tc.policy, tc.path); err == nil {
			t.Fatalf("write to %s (scope %q) was not refused", tc.path, tc.policy.WriteScope)
		}
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("a refused write created something outside the workspace: %v %v", entries, err)
	}
	for _, path := range []string{filepath.Join(root, "b"), filepath.Join(filepath.Dir(root), "escaped")} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a refused write created %s: %v", path, err)
		}
	}
}

func TestEditRequiresOneMatchAndPreservesPermissions(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "task.go")
	if err := os.WriteFile(path, []byte("before"), 0755); err != nil {
		t.Fatal(err)
	}
	executor := tools.Executor{Workspace: root, Policy: tools.Policy{Write: true}}
	call := provider.ToolCall{Name: "edit_file", Arguments: json.RawMessage(`{"path":"task.go","old":"before","new":"after"}`)}
	if _, err := tools.BoundWorkspaceForTest(t, executor).Execute(t.Context(), call); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(path)
	if err != nil || string(content) != "after" {
		t.Fatalf("edit not applied: %q %v", content, err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0755 {
		t.Fatalf("file mode changed: %v %v", info, err)
	}
	if _, err := tools.BoundWorkspaceForTest(t, executor).Execute(t.Context(), call); !errors.Is(err, tools.ErrArguments) {
		t.Fatalf("missing old text must fail, got %v", err)
	}
}

func TestReadOnlyPolicyRejectsMutationEvenIfToolNameIsInjected(t *testing.T) {
	executor := tools.Executor{Workspace: t.TempDir()}
	for _, name := range []string{"write_file", "edit_file", "append_file", "run_command"} {
		if _, err := tools.BoundWorkspaceForTest(t, executor).Execute(t.Context(), provider.ToolCall{Name: name, Arguments: json.RawMessage(`{}`)}); !errors.Is(err, tools.ErrPermission) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestAppendPreservesOriginalBytesAndChecksSourceHash(t *testing.T) {
	workspace := t.TempDir()
	if err := os.Mkdir(filepath.Join(workspace, "docs"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(workspace, "docs", "ideas.md")
	original := append(bytes.Repeat([]byte("history\r\n"), 1484), []byte("old ending")...)
	if len(original) != 13366 {
		t.Fatal("fixture size changed")
	}
	if err := os.WriteFile(path, original, 0750); err != nil {
		t.Fatal(err)
	}
	executor := tools.Executor{Workspace: workspace, Policy: tools.Policy{Write: true, WriteScope: []string{"docs"}}}
	hash := fmt.Sprintf("%x", sha256.Sum256(original))
	call := func(expected any) (string, error) {
		args, err := json.Marshal(map[string]any{"path": "docs/ideas.md", "content": "\nNew note.\n", "expected_sha256": expected})
		if err != nil {
			t.Fatal(err)
		}
		return tools.BoundWorkspaceForTest(t, executor).Execute(t.Context(), provider.ToolCall{Name: "append_file", Arguments: args})
	}
	for _, invalid := range []any{nil, "", fmt.Sprintf("%064d", 1)} {
		if _, err := call(invalid); err == nil {
			t.Fatalf("append accepted an absent or stale source hash: %v", invalid)
		}
		if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, original) {
			t.Fatalf("rejected append changed the original: %v", err)
		}
	}
	result, err := call(hash)
	if err != nil {
		t.Fatal(err)
	}
	want := append(bytes.Clone(original), []byte("\nNew note.\n")...)
	data, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(data, want) {
		t.Fatalf("append reserialized or lost original bytes: got %d, want %d: %v", len(data), len(want), err)
	}
	var receipt struct {
		Before string `json:"before_sha256"`
		After  string `json:"sha256"`
		Bytes  int    `json:"bytes"`
	}
	if err := json.Unmarshal([]byte(result), &receipt); err != nil || receipt.Before != hash ||
		receipt.After != fmt.Sprintf("%x", sha256.Sum256(want)) || receipt.Bytes != len(want) {
		t.Fatalf("append lost its exact source/result identity: %s %v", result, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0750 {
		t.Fatalf("append changed file permissions: %v %v", info, err)
	}
	if _, err := call(hash); err == nil {
		t.Fatal("replayed append repeated the suffix over changed content")
	}
	if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, want) {
		t.Fatal("stale append changed the completed result")
	}
}

func TestAppendRestoresRetainedBytesAndRechecksTargetBeforeCommit(t *testing.T) {
	for _, scenario := range []string{"damaged", "missing", "changed", "unavailable", "source-changed", "scope", "pure-restore"} {
		t.Run(scenario, func(t *testing.T) {
			workspace := t.TempDir()
			path := filepath.Join(workspace, "notes.md")
			original := []byte("old repeated line\r\nold repeated line\r\n")
			damaged := []byte("lost\x00")
			var expected *string
			if scenario != "missing" {
				if err := os.WriteFile(path, damaged, 0600); err != nil {
					t.Fatal(err)
				}
				hash := fmt.Sprintf("%x", sha256.Sum256(damaged))
				expected = &hash
			}
			calls := 0
			executor := tools.Executor{Workspace: workspace, Policy: tools.Policy{Write: true}}
			if scenario == "scope" {
				executor.Policy.WriteScope = []string{"elsewhere"}
			}
			executor.BaselineFile = func(_ context.Context, name string) ([]byte, json.RawMessage, error) {
				calls++
				if name != "notes.md" {
					t.Fatal("baseline selector changed path")
				}
				if scenario == "unavailable" || scenario == "source-changed" && calls > 1 {
					return nil, nil, errors.New("content_not_retained")
				}
				if scenario == "changed" {
					if err := os.WriteFile(path, []byte("concurrent change"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				return bytes.Clone(original), json.RawMessage(`{"run_id":"original","sequence":2}`), nil
			}
			exists, observed, err := executor.FileVersion(t.Context(), "notes.md")
			if err != nil || exists != (scenario != "missing") || expected != nil && observed != *expected {
				t.Fatalf("raw target identity unavailable after invalid text: %v %s %v", exists, observed, err)
			}
			suffix := "new note\n"
			if scenario == "pure-restore" {
				suffix = ""
			}
			raw, err := json.Marshal(map[string]any{"path": "notes.md", "content": suffix,
				"expected_sha256": expected, "restore_baseline": true})
			if err != nil {
				t.Fatal(err)
			}
			result, err := tools.BoundWorkspaceForTest(t, executor).Execute(t.Context(), provider.ToolCall{Name: "append_file", Arguments: raw})
			want := append(bytes.Clone(original), []byte(suffix)...)
			switch scenario {
			case "changed", "unavailable", "source-changed", "scope":
				if err == nil {
					t.Fatalf("unsafe restoration was accepted: %s", result)
				}
				want = damaged
				if scenario == "changed" {
					want = []byte("concurrent change")
				}
				if scenario == "scope" && calls != 0 {
					t.Fatal("denied write read its baseline")
				}
			default:
				if err != nil {
					t.Fatal(err)
				}
				var receipt struct {
					Source json.RawMessage `json:"source_ref"`
				}
				if json.Unmarshal([]byte(result), &receipt) != nil || !bytes.Contains(receipt.Source, []byte("original")) {
					t.Fatalf("restoration lost its original source: %s", result)
				}
			}
			data, readErr := os.ReadFile(path)
			if readErr != nil || !bytes.Equal(data, want) {
				t.Fatalf("restoration lost original/concurrent bytes: %q %v", data, readErr)
			}
			entries, err := os.ReadDir(workspace)
			if err != nil || len(entries) != 1 || entries[0].Name() != "notes.md" {
				t.Fatalf("failed write leaked staging files: %v %v", entries, err)
			}
		})
	}
}
