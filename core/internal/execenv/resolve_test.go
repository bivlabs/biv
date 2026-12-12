package execenv_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/execenv"
)

func executable(t *testing.T, root, name string) string {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLookupPreservesExplicitProjectAndPathPrecedence(t *testing.T) {
	workspace, global := t.TempDir(), t.TempDir()
	explicit := executable(t, workspace, "direct")
	globalCommand := executable(t, global, "wrangler")
	check := func(name, base string, want execenv.Resolution) {
		t.Helper()
		got := execenv.Resolve(workspace, base, name)
		if got.Status != execenv.Found || got.Executable != want.Executable || got.Source != want.Source ||
			got.Err() != nil || got.Workspace != workspace {
			t.Fatalf("lookup %q selected %+v, want %+v", name, got, want)
		}
	}
	check("./direct", "", execenv.Resolution{Executable: explicit, Source: "explicit"})
	check(explicit, "", execenv.Resolution{Executable: explicit, Source: "explicit"})
	check("wrangler", global, execenv.Resolution{Executable: globalCommand, Source: "path"})
	local := executable(t, workspace, "node_modules/.bin/wrangler")
	check("wrangler", global, execenv.Resolution{Executable: local, Source: "project"})
	second := executable(t, workspace, "venv/bin/wrangler")
	check("wrangler", global, execenv.Resolution{Executable: second, Source: "project"})
	first := executable(t, workspace, ".venv/bin/wrangler")
	check("wrangler", global, execenv.Resolution{Executable: first, Source: "project"})
	check("wrangler", "", execenv.Resolution{Executable: first, Source: "project"})
}

func TestImplicitRelativeMatchesKeepErrDotProtection(t *testing.T) {
	for _, component := range []string{"", ".", "local-bin"} {
		t.Run("component="+component, func(t *testing.T) {
			workspace, global := t.TempDir(), t.TempDir()
			executable(t, filepath.Join(workspace, component), "cloudflared")
			executable(t, global, "cloudflared")
			base := component + string(os.PathListSeparator) + global
			got := execenv.Resolve(workspace, base, "cloudflared")
			if got.Status != execenv.UnsafePath || got.Executable != "" || !errors.Is(got.Err(), exec.ErrDot) ||
				!strings.HasSuffix(got.SearchPath, string(os.PathListSeparator)+base) {
				t.Fatalf("relative provenance or first-match refusal changed: %+v, %v", got, got.Err())
			}
		})
	}
}

func TestEmptyPathDoesNotUseEnginePathOrImplicitWorkspace(t *testing.T) {
	workspace, global := t.TempDir(), t.TempDir()
	executable(t, workspace, "cloudflared")
	executable(t, global, "cloudflared")
	t.Setenv("PATH", global)
	got := execenv.Resolve(workspace, "", "cloudflared")
	if got.Status != execenv.NotFound || !errors.Is(got.Err(), exec.ErrNotFound) ||
		strings.HasSuffix(got.SearchPath, string(os.PathListSeparator)) || strings.Contains(got.SearchPath, global) {
		t.Fatalf("empty PATH gained a fallback: %+v", got)
	}
}

func TestNonExecutableMatchDoesNotHideALaterExecutable(t *testing.T) {
	workspace, global := t.TempDir(), t.TempDir()
	local := executable(t, workspace, ".venv/bin/tool")
	if err := os.Chmod(local, 0600); err != nil {
		t.Fatal(err)
	}
	got := execenv.Resolve(workspace, "", "tool")
	if got.Status != execenv.NotExecutable || !errors.Is(got.Err(), os.ErrPermission) {
		t.Fatalf("non-executable file became absent or executable: %+v, %v", got, got.Err())
	}
	want := executable(t, global, "tool")
	got = execenv.Resolve(workspace, global, "tool")
	if got.Status != execenv.Found || got.Executable != want || got.Source != "path" {
		t.Fatalf("non-executable project entry hid the PATH executable: %+v", got)
	}
}

func TestSnapshotsDistinguishOmissionFromEmptyAndOwnTheirValue(t *testing.T) {
	t.Setenv("PATH", "/fixture/runtime")
	empty := ""
	path := "/fixture/caller"
	first, second, omitted := execenv.Snapshot(&path), execenv.Snapshot(&empty), execenv.Snapshot(nil)
	path = "/changed"
	if *first != "/fixture/caller" || *second != "" || *omitted != "/fixture/runtime" ||
		execenv.Equal(nil, second) || !execenv.Equal(first, execenv.Clone(first)) {
		t.Fatal("snapshot fallback, identity or value ownership changed")
	}
	for _, invalid := range []string{"a\x00b", "a\nb", "a\rb", strings.Repeat("a", execenv.MaxPathBytes+1)} {
		if err := execenv.Validate(&invalid); !errors.Is(err, execenv.ErrInvalidPath) {
			t.Fatalf("invalid PATH accepted: %v", err)
		}
	}
	valid := strings.Repeat("a", execenv.MaxPathBytes)
	if execenv.Validate(nil) != nil || execenv.Validate(&empty) != nil || execenv.Validate(&valid) != nil {
		t.Fatal("valid PATH boundary rejected")
	}
}
